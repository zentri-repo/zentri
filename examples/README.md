# Examples

Labeled data that calibrates the coordinator's matching, and files the guides use.

- [`intents/`](intents/README.md): task-prompt pairs for intent dedup. `scripts/calibrate-intents.sh` scores them.
- [`symbols/`](symbols/README.md): symbol-name pairs for the near-duplicate symbol notice. `scripts/calibrate-symbols.sh` scores them.
- [`symbols/docs/`](symbols/docs/README.md): symbol pairs with doc comments for the doc-text signal of the same notice. `scripts/calibrate-symbol-docs.sh` scores them.
- [`runner/`](runner/): a factory runner's config and systemd unit, from the [runner guide](https://zentri.dev/guides/factory-runner/). A test loads the config.

The scripted collision scenario is `make demo` (`scripts/e2e-m4.sh`), and `make demo-record` records it (ADR-0015).
