#!/usr/bin/env python3

# Manages the metrics history CSV and renders it as a Markdown summary with charts.
# Usage:
#   history.py add <history.csv> <new.csv>   add the new row (replaces a row with the same date)
#   history.py summary <history.csv>         print a Markdown summary with Mermaid charts

import csv
import sys

# Column, chart title, y-axis label.
CHARTS = [
    ("go_code_lines", "Go lines of code", "Lines"),
    ("go_test_lines", "Go lines of tests", "Lines"),
    ("api_endpoints", "API endpoints", "Endpoints"),
    ("cli_commands", "CLI commands", "Commands"),
    ("test_data_files", "Test data files", "Files"),
    ("unit_test_coverage", "Unit test coverage (%)", "Percent"),
]

# Only the most recent days are charted, to keep the x-axis readable.
MAX_POINTS = 90


def read_rows(path):
    try:
        with open(path, newline="") as f:
            return list(csv.DictReader(f))
    except FileNotFoundError:
        return []


def add(history_path, new_path):
    new_rows = read_rows(new_path)
    fields = list(new_rows[0].keys())
    dates = {r["date"] for r in new_rows}
    rows = [r for r in read_rows(history_path) if r["date"] not in dates] + new_rows
    rows.sort(key=lambda r: r["date"])
    with open(history_path, "w", newline="") as f:
        w = csv.DictWriter(f, fieldnames=fields, extrasaction="ignore", restval="")
        w.writeheader()
        w.writerows(rows)


def number(value):
    try:
        return float(value)
    except (TypeError, ValueError):
        return None


def fmt(value):
    if value is None:
        return "n/a"
    return f"{value:g}"


def summary(history_path):
    rows = read_rows(history_path)
    if not rows:
        print("No metrics yet.")
        return
    last = rows[-1]
    prev = rows[-2] if len(rows) > 1 else None

    out = ["# Code metrics", ""]
    out.append(f"Latest: {last['date']} (commit `{last['commit']}`). Days recorded: {len(rows)}.")
    out.append("")
    out.append("| Metric | Value | Change |")
    out.append("| --- | ---: | ---: |")
    for col, title, _ in CHARTS + [("go_generated_lines", "Go lines (generated)", "")]:
        cur = number(last.get(col))
        old = number(prev.get(col)) if prev else None
        change = "" if cur is None or old is None else f"{cur - old:+g}"
        out.append(f"| {title} | {fmt(cur)} | {change} |")
    out.append("")

    recent = rows[-MAX_POINTS:]
    for col, title, axis in CHARTS:
        points = [(r["date"][5:], number(r.get(col))) for r in recent]
        points = [(d, v) for d, v in points if v is not None]
        if not points:
            continue
        labels = ", ".join(f'"{d}"' for d, _ in points)
        values = ", ".join(fmt(v) for _, v in points)
        out += [
            "```mermaid",
            "xychart-beta",
            f'  title "{title}"',
            f"  x-axis [{labels}]",
            f'  y-axis "{axis}"',
            f"  line [{values}]",
            "```",
            "",
        ]
    print("\n".join(out))


def main():
    if len(sys.argv) == 4 and sys.argv[1] == "add":
        add(sys.argv[2], sys.argv[3])
    elif len(sys.argv) == 3 and sys.argv[1] == "summary":
        summary(sys.argv[2])
    else:
        sys.exit("usage: history.py add <history.csv> <new.csv> | summary <history.csv>")


if __name__ == "__main__":
    main()
