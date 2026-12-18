#!/usr/bin/env python3
"""One-off comparison: same taxonomy tree-walk as classify_categories.py, but backed
by an Ollama LLM instead of laya-multilingual. Used to check whether a general LLM's
world knowledge (e.g. "Gowin" = FPGA vendor) succeeds where the small classifier failed.

Usage:
    python3 classify_llm.py --model qwen2.5:14b --limit 20
"""

import argparse
import json
import time

import requests

from classify_categories import (
    MAX_OPTIONS, STOP_HERE, describe_option, direct_children,
    fetch_dataset, load_db_config, load_taxonomy,
)

import psycopg2

OLLAMA_URL = "http://localhost:11434/api/chat"


def ask_choice_llm(model, item_text, criteria, instructions):
    options_text = "\n".join(f"- {k}: {v}" for k, v in criteria.items())
    system = f"Ти -- класифікатор товарів. {instructions}\nВідповідай лише JSON.\n\nВаріанти:\n{options_text}"
    schema = {"type": "object", "properties": {"choice": {"type": "string", "enum": list(criteria.keys())}}, "required": ["choice"]}
    payload = {
        "model": model,
        "messages": [{"role": "system", "content": system}, {"role": "user", "content": f"Товар: {item_text}"}],
        "format": schema,
        "stream": False,
        "options": {"temperature": 0},
    }
    resp = requests.post(OLLAMA_URL, json=payload, timeout=180)
    resp.raise_for_status()
    return json.loads(resp.json()["message"]["content"])["choice"], None


def classify_path_llm(model, item_text, paths):
    path, trail = "", []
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
            group_criteria = {f"Група {i+1}": ", ".join(c) for i, c in enumerate(chunks)}
            group_choice, _ = ask_choice_llm(model, item_text, group_criteria, "Оберіть групу підкатегорій, яка найкраще підходить для цього товару.")
            chosen_keys = chunks[int(group_choice.split()[-1]) - 1]
            criteria = {k: criteria[k] for k in chosen_keys}

        chosen, _ = ask_choice_llm(model, item_text, criteria, "Яка категорія найкраще підходить для цього товару?")
        trail.append(chosen)
        if chosen == STOP_HERE:
            break
        path = f"{path}/{chosen}" if path else chosen
    return path, trail


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument("--model", default="qwen2.5:14b")
    parser.add_argument("--limit", type=int, default=20)
    args = parser.parse_args()

    paths = load_taxonomy()
    conn = psycopg2.connect(**load_db_config())
    rows = fetch_dataset(conn, "categories", args.limit)
    conn.close()

    print(f"Classifying {len(rows)} categories with {args.model}...\n")
    durations = []
    for row_id, label, classify_text in rows:
        t0 = time.perf_counter()
        path, trail = classify_path_llm(args.model, classify_text, paths)
        elapsed = time.perf_counter() - t0
        durations.append(elapsed)
        print(f"[{row_id}] {label[:55]:<57} => {path}")
        print(f"       {' -> '.join(trail)}  ({elapsed*1000:.0f} ms)")

    n, total = len(durations), sum(durations)
    print(f"\nDone: {n} items, total {total:.2f}s, avg {total/n*1000:.0f} ms/item")


if __name__ == "__main__":
    main()
