# Third-party notices

hamstor is licensed under `AGPL-3.0-only`. This file lists its direct dependencies and their licenses. All of them are compatible with the AGPL.

## Included in the binary

| Component | Version | License | Use |
|---|---|---|---|
| [Go standard library](https://go.dev/) | 1.24 (Debian `golang-go`) | BSD-3-Clause | Backend (HTTP/TLS server, logging, crypto) |
| [Svelte](https://svelte.dev/) | 5.59.1 | MIT | Frontend runtime, bundled into the embedded SPA |

The backend uses no Go modules besides the standard library. Of the npm packages, only Svelte's runtime is bundled into the frontend; its helper packages (e.g. `clsx`, `esm-env`, `devalue`, all MIT) are not (checked with a source-map build: every bundled module comes from `node_modules/svelte`). The license texts of the Go standard library and of Svelte are in the package's `/usr/share/doc/hamstor/copyright`, taken from the versions used for the build.

## Linked dynamically (system library)

| Component | Version | License | Use |
|---|---|---|---|
| [Linux-PAM](https://github.com/linux-pam/linux-pam) (`libpam.so.0`, Debian `libpam0g`) | 1.7.0 (Debian 13) | BSD-3-Clause, or GPL-2.0-or-later at the recipient's choice | Login via PAM; the binary links against the system library, which is not distributed with hamstor |

## Build tools only (not included in the binary)

These npm packages are `devDependencies` in `web/package.json`. They are needed to build the frontend, but their code is not part of the resulting binary.

| Component | Version | License |
|---|---|---|
| [Vite](https://vite.dev/) | 8.3.8 | MIT |
| [@sveltejs/vite-plugin-svelte](https://github.com/sveltejs/vite-plugin-svelte) | 7.3.1 | MIT |
| [svelte-check](https://github.com/sveltejs/language-tools) | 4.7.8 | MIT |
| [TypeScript](https://www.typescriptlang.org/) | 6.0.3 | Apache-2.0 |
| [@tsconfig/svelte](https://github.com/tsconfig/bases) | 5.0.9 | MIT |

Their transitive dependencies (see `web/package-lock.json`) are under MIT, Apache-2.0, ISC, BSD-3-Clause and MPL-2.0 (`lightningcss`, used by Vite for CSS processing). MPL-2.0 is compatible with the AGPL.

## Build environment (Debian packages)

`golang-go`, `nodejs` and `npm` from Debian 13 are used to build hamstor. They are not distributed with it.
