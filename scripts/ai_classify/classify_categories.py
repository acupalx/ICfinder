#!/usr/bin/env python3
"""Classify ICFinder categories/products with laya-multilingual against the real taxonomy.

Walks db/normalized_categories.json level by level (top-level -> leaf), asking the
model to pick the best-matching child at each step, so the result is always one of
the exact normalized_name paths the Go pipeline (db/normalize.go) already uses.

Usage:
    pip install -r scripts/ai_classify/requirements.txt
    python3 scripts/ai_classify/classify_categories.py                   # dry run, 20 unmatched categories
    python3 scripts/ai_classify/classify_categories.py --limit 100
    python3 scripts/ai_classify/classify_categories.py --source products # classify raw product names instead
    python3 scripts/ai_classify/classify_categories.py --apply           # write normalized_id back (default: dry run)

DB connection is read the same way the Go server reads it: cmd/server/config.json,
overridable with DB_HOST / DB_USER / DB_PASSWORD / DB_NAME env vars.
"""

import argparse
import json
import os
import time
from pathlib import Path

import laya
import psycopg2

REPO_ROOT = Path(__file__).resolve().parents[2]
CONFIG_PATH = REPO_ROOT / "cmd" / "server" / "config.json"
TAXONOMY_PATH = REPO_ROOT / "db" / "normalized_categories.json"

MAX_OPTIONS = 18  # laya's own docs: keep choice questions under ~20 options
STOP_HERE = "- (без уточнення)"


def load_db_config():
    cfg = json.loads(CONFIG_PATH.read_text())["database"]
    return {
        "host": os.environ.get("DB_HOST", cfg["host"]),
        "port": cfg["port"],
        "user": os.environ.get("DB_USER", cfg["user"]),
        "password": os.environ.get("DB_PASSWORD", cfg["password"]),
        "dbname": os.environ.get("DB_NAME", cfg["dbname"]),
    }


def load_taxonomy():
    return json.loads(TAXONOMY_PATH.read_text())


def direct_children(paths, prefix):
    """Immediate child names of `prefix` ("" = root) in the taxonomy path list."""
    children, seen = [], set()
    for p in paths:
        if prefix == "":
            head = p.split("/")[0]
        elif p == prefix or not p.startswith(prefix + "/"):
            continue
        else:
            head = p[len(prefix) + 1:].split("/")[0]
        if head not in seen:
            seen.add(head)
            children.append(head)
    return children


def ask_choice(agent, item_text, criteria, instructions):
    question = {"type": "choice", "instructions": instructions, "criteria": criteria}
    result = agent.predict({"name": item_text}, {"pick": question})
    answer = result["answers"]["pick"]
    return answer["choice"], answer["confidence"]


def describe_option(paths, full_path):
    """Describe a candidate by its own children (one level of lookahead) -- bare category
    names carry almost no signal on their own, but a real keyword list does. Joined with
    "; " rather than ", " because many category names contain internal commas themselves
    (e.g. "Діоди, діодні мости, стабілітрони"), which otherwise blurs option boundaries."""
    grandchildren = direct_children(paths, full_path)
    if grandchildren:
        return "; ".join(grandchildren).lower()
    return full_path.rsplit("/", 1)[-1].lower()


def classify_path(agent, item_text, paths):
    """Walk the taxonomy tree, picking the best child at each level. Returns (path, trail)."""
    path = ""
    trail = []
    while True:
        children = direct_children(paths, path)
        if not children:
            break

        criteria = {opt: describe_option(paths, f"{path}/{opt}" if path else opt) for opt in children}
        if path in paths and path != "":
            criteria[STOP_HERE] = "залишити на цьому рівні, без подальшої деталізації"

        if len(criteria) > MAX_OPTIONS:
            chunk_size = MAX_OPTIONS - 1
            keys = list(criteria.keys())
            chunks = [keys[i:i + chunk_size] for i in range(0, len(keys), chunk_size)]
            group_criteria = {f"Група {i + 1}": ", ".join(c) for i, c in enumerate(chunks)}
            group_choice, _ = ask_choice(
                agent, item_text, group_criteria,
                "Оберіть групу підкатегорій, яка найкраще підходить для цього товару.",
            )
            chosen_keys = chunks[int(group_choice.split()[-1]) - 1]
            criteria = {k: criteria[k] for k in chosen_keys}

        chosen, confidence = ask_choice(
            agent, item_text, criteria,
            "Яка категорія найкраще підходить для цього товару?",
        )
        trail.append((chosen, confidence))

        if chosen == STOP_HERE:
            break
        path = f"{path}/{chosen}" if path else chosen

    return path, trail


def fetch_dataset(conn, source, limit):
    """Returns (row_id, label, classify_text) tuples. `label` is what to print/apply
    against; `classify_text` is what actually gets fed to the model.

    For categories, a bare name like "AGM" or "Gowin" is often a brand/vendor filter
    facet on the shop's own site, not a descriptive label -- the model has no way to
    guess "Gowin" means FPGA boards from the name alone. Real product samples from
    that category give it the context the name doesn't. Categories with zero products
    are skipped outright: there's nothing to classify and nothing to gain from it.
    """
    cur = conn.cursor()
    if source == "categories":
        cur.execute(
            """
            SELECT c.category_id, c.category_name,
                   (SELECT string_agg(p.product_name, ' | ')
                    FROM (SELECT product_name, product_id FROM products
                          WHERE category_id = c.category_id
                          ORDER BY product_id LIMIT 3) p) AS samples
            FROM categories c
            WHERE c.normalized_id IS NULL
              AND EXISTS (SELECT 1 FROM products p WHERE p.category_id = c.category_id)
            ORDER BY c.category_id
            LIMIT %s
            """,
            (limit,),
        )
        rows = [(cid, name, f"{name} (наприклад: {samples})") for cid, name, samples in cur.fetchall()]
    else:
        cur.execute("SELECT product_id, product_name FROM products ORDER BY random() LIMIT %s", (limit,))
        rows = [(pid, name, name) for pid, name in cur.fetchall()]
    cur.close()
    return rows


def apply_results(conn, results):
    cur = conn.cursor()
    cur.execute("SELECT normalized_name, normalized_id FROM normalizedCategories")
    name_to_id = dict(cur.fetchall())

    updated = 0
    for category_id, _text, predicted_path, _trail in results:
        normalized_id = name_to_id.get(predicted_path)
        if normalized_id is None:
            continue
        cur.execute(
            "UPDATE categories SET normalized_id = %s WHERE category_id = %s AND normalized_id IS NULL",
            (normalized_id, category_id),
        )
        updated += cur.rowcount
    conn.commit()
    cur.close()
    return updated


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--source", choices=["categories", "products"], default="categories")
    parser.add_argument("--limit", type=int, default=20)
    parser.add_argument("--apply", action="store_true", help="write normalized_id back to categories (default: dry run)")
    args = parser.parse_args()

    if args.apply and args.source != "categories":
        parser.error("--apply only makes sense with --source categories")

    paths = load_taxonomy()

    try:
        conn = psycopg2.connect(**load_db_config())
    except psycopg2.OperationalError as e:
        raise SystemExit(
            f"Could not connect to the database: {e}\n"
            "Set DB_HOST / DB_USER / DB_PASSWORD / DB_NAME to override cmd/server/config.json."
        )
    rows = fetch_dataset(conn, args.source, args.limit)

    if not rows:
        print(f"Nothing to classify (source={args.source}).")
        conn.close()
        return

    print("Loading laya-multilingual...")
    t0 = time.perf_counter()
    agent = laya.load("convaiinnovations/laya-multilingual")
    print(f"  loaded in {time.perf_counter() - t0:.1f}s\n")

    print(f"Classifying {len(rows)} {args.source} item(s)...\n")
    results, durations = [], []
    for row_id, label, classify_text in rows:
        t0 = time.perf_counter()
        path, trail = classify_path(agent, classify_text, paths)
        elapsed = time.perf_counter() - t0
        durations.append(elapsed)
        results.append((row_id, label, path, trail))

        conf_str = " -> ".join(f"{c}({conf:.2f})" for c, conf in trail)
        print(f"[{row_id}] {label[:60]:<62} => {path}")
        print(f"       {conf_str}  ({elapsed * 1000:.0f} ms)")

    n, total = len(durations), sum(durations)
    print(f"\nDone: {n} items, total {total:.2f}s, avg {total / n * 1000:.0f} ms/item")

    if args.apply:
        updated = apply_results(conn, results)
        print(f"Applied: {updated} categories updated with normalized_id.")
    else:
        print("Dry run only -- rerun with --apply to write normalized_id back to the categories table.")

    conn.close()


if __name__ == "__main__":
    main()
