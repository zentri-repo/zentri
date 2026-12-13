import tempfile
import unittest
from pathlib import Path

import todo


class TodoTest(unittest.TestCase):
    def test_added_items_are_listed_in_order(self):
        with tempfile.TemporaryDirectory() as folder:
            store = Path(folder) / "todo.json"
            todo.add("buy milk", store)
            todo.add("call Sam", store)
            self.assertEqual(todo.render(todo.load(store)), "1. buy milk\n2. call Sam")

    def test_an_empty_list_says_so(self):
        self.assertEqual(todo.render([]), "Nothing to do.")


if __name__ == "__main__":
    unittest.main()
