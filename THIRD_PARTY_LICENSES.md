# Third-party licenses

Healthbase is licensed under AGPL-3.0-or-later (see [LICENSE](LICENSE)). This
file lists the Go modules compiled into the `healthbased` binary.

`make licenses` regenerates the list with
[go-licenses](https://github.com/google/go-licenses) and fails if a dependency
uses a license outside the AGPL-compatible allowlist in the `Makefile` (MIT,
ISC, BSD-2-Clause, BSD-3-Clause, Apache-2.0, MPL-2.0, Zlib). Run it after
changing dependencies and update this file.

Last checked: 2026-12-03, all compatible.

| Module | Version | License |
| --- | --- | --- |
| [github.com/danielgtaylor/huma/v2](https://github.com/danielgtaylor/huma/blob/v2.41.0/LICENSE.md) | v2.41.0 | MIT |
| [github.com/dustin/go-humanize](https://github.com/dustin/go-humanize/blob/v1.1.0/LICENSE) | v1.1.0 | MIT |
| [github.com/go-chi/chi/v5](https://github.com/go-chi/chi/blob/v5.5.0/LICENSE) | v5.5.0 | MIT |
| [github.com/google/uuid](https://github.com/google/uuid/blob/v1.6.0/LICENSE) | v1.6.0 | BSD-3-Clause |
| [github.com/mfridman/interpolate](https://github.com/mfridman/interpolate/blob/v0.2.0/LICENSE.txt) | v0.2.0 | MIT |
| [github.com/pressly/goose/v3](https://github.com/pressly/goose/blob/v3.30.2/LICENSE) | v3.30.2 | MIT |
| [github.com/remyoudompheng/bigfft](https://github.com/remyoudompheng/bigfft/blob/24d4a6f8daec/LICENSE) | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| [go.uber.org/multierr](https://github.com/uber-go/multierr/blob/v1.11.0/LICENSE.txt) | v1.11.0 | MIT |
| [golang.org/x/crypto](https://cs.opensource.google/go/x/crypto/+/v0.59.0:LICENSE) | v0.59.0 | BSD-3-Clause |
| [golang.org/x/sync](https://cs.opensource.google/go/x/sync/+/v0.25.0:LICENSE) | v0.25.0 | BSD-3-Clause |
| [golang.org/x/sys](https://cs.opensource.google/go/x/sys/+/v0.50.0:LICENSE) | v0.50.0 | BSD-3-Clause |
| [golang.org/x/term](https://cs.opensource.google/go/x/term/+/v0.48.0:LICENSE) | v0.48.0 | BSD-3-Clause |
| [modernc.org/libc](https://gitlab.com/cznic/libc/-/blob/v1.80.2/LICENSE) | v1.80.2 | BSD-3-Clause |
| [modernc.org/mathutil](https://gitlab.com/cznic/mathutil/-/blob/v1.7.1/LICENSE) | v1.7.1 | BSD-3-Clause |
| [modernc.org/memory](https://gitlab.com/cznic/memory/-/blob/v1.12.1/LICENSE) | v1.12.1 | BSD-3-Clause |
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite/-/blob/v1.64.0/LICENSE) | v1.64.0 | BSD-3-Clause (embeds SQLite, which is public domain) |

The Go standard library (including the time zone database compiled in via
`time/tzdata`) is BSD-3-Clause. The runtime base image,
`gcr.io/distroless/static:nonroot`, is not part of this repository and is
distributed by its maintainers under their own licenses.
