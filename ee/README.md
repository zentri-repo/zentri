# ee/

Code in this directory is source-available under the Zentri Enterprise License in [`LICENSE`](LICENSE). That license is a draft. It is not in force until the owner and legal counsel approve a final version. Everything outside `ee/` is Apache-2.0.

[ADR-0002](../docs/adr/0002-open-core-boundary.md) sets the boundary. In short:

- Core code never imports `ee/`. `ee/` packages register through interfaces that the core defines.
- CI builds and tests the core with `ee/` removed, and `-tags oss` builds a pure Apache-2.0 binary.
- A license key gates `ee/` features at runtime. Core features never change behavior because of license state.
- New features default to the core. A pull request that adds code here must say why the feature belongs on the paid side.

Every source file here starts with `SPDX-License-Identifier: LicenseRef-Zentri-Enterprise` in its first five lines. `scripts/check-license-headers.sh` enforces it.

The directory holds no code yet.
