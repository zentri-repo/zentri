"""A to-do list kept in todo.json."""

import json
import sys
from pathlib import Path

STORE = Path("todo.json")


def load(store=STORE):
    return json.loads(store.read_text()) if store.exists() else []


def add(text, store=STORE):
    items = load(store)
    items.append({"text": text})
    store.write_text(json.dumps(items, indent=2) + "\n")


def render(items):
    return "\n".join(f"{n}. {item['text']}" for n, item in enumerate(items, 1)) or "Nothing to do."


def main(argv):
    if len(argv) == 2 and argv[0] == "add":
        add(argv[1])
    elif argv != ["list"]:
        print('usage: todo.py add "TEXT" | list', file=sys.stderr)
        return 2
    print(render(load()))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
