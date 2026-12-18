#!/usr/bin/env python3
"""Export ICFinder's confidently-matched categories into laya's fine-tuning schema.

Reuses classify_categories.py's exact taxonomy-walk and option-building logic, so the
fine-tuned model trains on precisely the same decisions it's asked to make at inference
time (see describe_option/direct_children there).

Source data: categories.normalized_id already set by stages 1-3 of db/normalize.go
(exact/leaf/keyword string matching) -- high-confidence, real ground truth, no manual
labeling needed. Stage 4 (AI-guessed) matches are intentionally excluded.

Output: JSON Lines with the {state, questions, gold} schema used by laya's official
fine-tuning notebook (notebooks/laya_finetune_typed_decisions_2xT4_kaggle.ipynb in
github.com/NandhaKishorM/laya) -- one row per taxonomy-level decision along each
category's correct path. Upload the output file as a Kaggle dataset and swap that
notebook's "load_dataset(...)" cell for reading this file instead.

Usage:
    python3 export_finetune_dataset.py --out train_items.jsonl
"""

import argparse
import json

import psycopg2

from classify_categories import MAX_OPTIONS, STOP_HERE, describe_option, direct_children, load_db_config, load_taxonomy


def fetch_labeled_categories(conn, limit):
    cur = conn.cursor()
    cur.execute(
        """
        SELECT c.category_id, c.category_name, nc.normalized_name,
               (SELECT string_agg(p.product_name, ' | ')
                FROM (SELECT product_name, product_id FROM products
                      WHERE category_id = c.category_id
                      ORDER BY product_id LIMIT 3) p) AS samples
        FROM categories c
        JOIN normalizedCategories nc ON nc.normalized_id = c.normalized_id
        ORDER BY c.category_id
        LIMIT %s
        """,
        (limit,),
    )
    rows = cur.fetchall()
    cur.close()
    return rows


def build_rows(item_text, correct_path, paths):
    """Yield (state, questions, gold) JSON strings for every decision along correct_path."""
    segments = correct_path.split("/")
    path = ""
    for depth in range(len(segments) + 1):
        children = direct_children(paths, path)
        if not children:
            break

        criteria = {opt: describe_option(paths, f"{path}/{opt}" if path else opt) for opt in children}
        if path in paths and path != "":
            criteria[STOP_HERE] = "залишити на цьому рівні, без подальшої деталізації"

        if len(criteria) > MAX_OPTIONS:
            # classify_categories.py falls back to a group-selection sub-question here;
            # faking that label correctly needs the same chunking in the loop, not worth
            # it for the handful of nodes this hits -- skip this level, keep walking.
            if depth >= len(segments):
                break
            path = "/".join(segments[: depth + 1])
            continue

        correct = segments[depth] if depth < len(segments) else STOP_HERE
        if correct not in criteria:
            break  # correct_path doesn't align with the live taxonomy tree; stop here

        probabilities = {k: (1.0 if k == correct else 0.0) for k in criteria}
        state = json.dumps({"name": item_text}, ensure_ascii=False)
        questions = json.dumps(
            {
                "pick": {
                    "type": "choice",
                    "instructions": "Яка категорія найкраще підходить для цього товару?",
                    "criteria": criteria,
                }
            },
            ensure_ascii=False,
        )
        gold = json.dumps({"pick": {"probabilities": probabilities}}, ensure_ascii=False)
        yield state, questions, gold

        if correct == STOP_HERE:
            break
        path = f"{path}/{correct}" if path else correct


def main():
    parser = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    parser.add_argument("--out", default="train_items.jsonl")
    parser.add_argument("--limit", type=int, default=5000)
    args = parser.parse_args()

    paths = load_taxonomy()
    conn = psycopg2.connect(**load_db_config())
    rows = fetch_labeled_categories(conn, args.limit)
    conn.close()

    n_written = 0
    with open(args.out, "w", encoding="utf-8") as f:
        for _category_id, name, normalized_name, samples in rows:
            item_text = f"{name} (наприклад: {samples})" if samples else name
            for state, questions, gold in build_rows(item_text, normalized_name, paths):
                f.write(json.dumps({"state": state, "questions": questions, "gold": gold}, ensure_ascii=False) + "\n")
                n_written += 1

    print(f"{len(rows)} labeled categories -> {n_written} training decisions written to {args.out}")


if __name__ == "__main__":
    main()
