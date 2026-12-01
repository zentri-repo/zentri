# Examples

Labeled data that calibrates the coordinator's matching.

- [`intents/`](intents/README.md): task-prompt pairs for intent dedup. `scripts/calibrate-intents.sh` scores them.
- [`symbols/`](symbols/README.md): symbol-name pairs for the near-duplicate symbol notice. `scripts/calibrate-symbols.sh` scores them.

The scripted collision scenario is `make demo` (`scripts/e2e-m4.sh`), and `make demo-record` records it (ADR-0015).
