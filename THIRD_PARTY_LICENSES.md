# Third-party licenses

Healthbase is licensed under AGPL-3.0-or-later (see [LICENSE](LICENSE)). This
file lists the Go modules compiled into the `healthbased` binary.

`make licenses` regenerates the list with
[go-licenses](https://github.com/google/go-licenses) and fails if a dependency
uses a license outside the AGPL-compatible allowlist in the `Makefile` (MIT,
ISC, BSD-2-Clause, BSD-3-Clause, Apache-2.0, MPL-2.0, Zlib). Run it after
changing dependencies and update this file.

Last checked: 2026-12-05, all compatible. go-licenses can't classify the
MIT No Attribution license of `github.com/segmentio/asm`, so the `Makefile`
skips that module and it was checked by hand.

| Module | Version | License |
| --- | --- | --- |
| [github.com/danielgtaylor/huma/v2](https://github.com/danielgtaylor/huma/blob/v2.41.0/LICENSE.md) | v2.41.0 | MIT |
| [github.com/dustin/go-humanize](https://github.com/dustin/go-humanize/blob/v1.1.0/LICENSE) | v1.1.0 | MIT |
| [github.com/go-chi/chi/v5](https://github.com/go-chi/chi/blob/v5.5.0/LICENSE) | v5.5.0 | MIT |
| [github.com/google/jsonschema-go](https://github.com/google/jsonschema-go/blob/v0.4.3/LICENSE) | v0.4.3 | MIT |
| [github.com/google/uuid](https://github.com/google/uuid/blob/v1.6.0/LICENSE) | v1.6.0 | BSD-3-Clause |
| [github.com/mfridman/interpolate](https://github.com/mfridman/interpolate/blob/v0.2.0/LICENSE.txt) | v0.2.0 | MIT |
| [github.com/modelcontextprotocol/go-sdk](https://github.com/modelcontextprotocol/go-sdk/blob/v1.9.0/LICENSE) | v1.9.0 | Apache-2.0 for new contributions, MIT for earlier ones (both in its LICENSE) |
| [github.com/pressly/goose/v3](https://github.com/pressly/goose/blob/v3.30.2/LICENSE) | v3.30.2 | MIT |
| [github.com/remyoudompheng/bigfft](https://github.com/remyoudompheng/bigfft/blob/24d4a6f8daec/LICENSE) | v0.0.0-20230129092748-24d4a6f8daec | BSD-3-Clause |
| [github.com/segmentio/asm](https://github.com/segmentio/asm/blob/v1.2.1/LICENSE) | v1.2.1 | MIT-0 (MIT No Attribution) |
| [github.com/segmentio/encoding](https://github.com/segmentio/encoding/blob/v0.5.4/LICENSE) | v0.5.4 | MIT |
| [github.com/yosida95/uritemplate/v3](https://github.com/yosida95/uritemplate/blob/v3.0.2/LICENSE) | v3.0.2 | BSD-3-Clause |
| [go.uber.org/multierr](https://github.com/uber-go/multierr/blob/v1.11.0/LICENSE.txt) | v1.11.0 | MIT |
| [golang.org/x/crypto](https://cs.opensource.google/go/x/crypto/+/v0.59.0:LICENSE) | v0.59.0 | BSD-3-Clause |
| [golang.org/x/oauth2](https://cs.opensource.google/go/x/oauth2/+/v0.35.0:LICENSE) | v0.35.0 | BSD-3-Clause |
| [golang.org/x/sync](https://cs.opensource.google/go/x/sync/+/v0.25.0:LICENSE) | v0.25.0 | BSD-3-Clause |
| [golang.org/x/sys](https://cs.opensource.google/go/x/sys/+/v0.50.0:LICENSE) | v0.50.0 | BSD-3-Clause |
| [golang.org/x/term](https://cs.opensource.google/go/x/term/+/v0.48.0:LICENSE) | v0.48.0 | BSD-3-Clause |
| [golang.org/x/time](https://cs.opensource.google/go/x/time/+/v0.16.0:LICENSE) | v0.16.0 | BSD-3-Clause |
| [modernc.org/libc](https://gitlab.com/cznic/libc/-/blob/v1.80.2/LICENSE) | v1.80.2 | BSD-3-Clause |
| [modernc.org/mathutil](https://gitlab.com/cznic/mathutil/-/blob/v1.7.1/LICENSE) | v1.7.1 | BSD-3-Clause |
| [modernc.org/memory](https://gitlab.com/cznic/memory/-/blob/v1.12.1/LICENSE) | v1.12.1 | BSD-3-Clause |
| [modernc.org/sqlite](https://gitlab.com/cznic/sqlite/-/blob/v1.64.0/LICENSE) | v1.64.0 | BSD-3-Clause (embeds SQLite, which is public domain) |

## htmx

`internal/webui/static/htmx.min.js` is [htmx](https://htmx.org) 2.0.11, from
the `htmx.org` npm package (tarball checked against the registry's sha512
integrity hash), under the Zero-Clause BSD license:

> Permission to use, copy, modify, and/or distribute this software for any
> purpose with or without fee is hereby granted.
>
> THE SOFTWARE IS PROVIDED “AS IS” AND THE AUTHOR DISCLAIMS ALL WARRANTIES
> WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED WARRANTIES OF
> MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR BE LIABLE FOR ANY
> SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES OR ANY DAMAGES
> WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS, WHETHER IN AN ACTION
> OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION, ARISING OUT OF OR IN
> CONNECTION WITH THE USE OR PERFORMANCE OF THIS SOFTWARE.

## openGym exercise catalogue

`internal/adapters/opengym/catalogue.json` holds the names and muscle names of
the exercises in [openGym](https://github.com/DuarteSantos8/openGym)'s
catalogue, extracted by `internal/adapters/opengym/gencatalogue` (the file
records the commit). No descriptions, instructions or media are included; the
exercise media is licensed separately and is not used. Per openGym's
`NOTICE.md`:

- Entries that came from **ExerciseDB v1** by AscendAPI, through
  [hasaneyldrm/exercises-dataset](https://github.com/hasaneyldrm/exercises-dataset),
  are under the MIT License, Copyright (c) 2026 Hasan Emir Yıldırım:

  > Permission is hereby granted, free of charge, to any person obtaining a copy
  > of this software and associated documentation and data files (the
  > "Software"), to deal in the Software without restriction, including without
  > limitation the rights to use, copy, modify, merge, publish, distribute,
  > sublicense, and/or sell copies of the Software, and to permit persons to whom
  > the Software is furnished to do so, subject to the following conditions:
  >
  > The above copyright notice and this permission notice shall be included in
  > all copies or substantial portions of the Software.
  >
  > THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
  > IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
  > FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
  > AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
  > LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
  > OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
  > SOFTWARE.

- The other entries and the muscle-map corrections are openGym's own,
  Copyright (C) 2026 Duarte Santos, under the GNU AGPL v3.0, the same license
  family as Healthbase.

The muscle vocabulary in `internal/adapters/opengym/muscles.go` follows
openGym's `frontend/src/lib/muscles.js` (AGPL-3.0).

## Other

The Go standard library (including the time zone database compiled in via
`time/tzdata`) is BSD-3-Clause. The runtime base image,
`gcr.io/distroless/static:nonroot`, is not part of this repository and is
distributed by its maintainers under their own licenses.
