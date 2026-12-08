# Third-Party Licenses and Attributions

This project (`unified2api`) is licensed under the MIT License ([`LICENSE`](LICENSE)) and incorporates or adapts components from the following upstream open-source projects:

---

## opencode2api

- Source: [`jasonxu114514/opencode2api`](https://github.com/jasonxu114514/opencode2api) and [`Thanhh2615/opencode2api`](https://github.com/Thanhh2615/opencode2api)
- Adapted location: `internal/providers/opencode`
- Upstream License: **GNU General Public License v3.0 (GPL-3.0)** — full upstream text available at <https://www.gnu.org/licenses/gpl-3.0.txt>
- Modification Notice (GPL-3.0 Section 5a): Modified and adapted for embedded multi-provider hub operation in `unified2api` (2026-12-08), including `Embedded` runtime hooks, `hub.ConfigStore` persistence, Hub redactor integration, and fork-aware update tracking.

---

## claude2api

- Source: [`basketikun/claude2api`](https://github.com/basketikun/claude2api)
- Adapted location: `internal/providers/claude`
- License: MIT

```text
MIT License

Copyright (c) 2026 basketikun

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the "Software"), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in all
copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED "AS IS", WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN THE
SOFTWARE.
```

---

## ai-route (`internal/warp`)

- Source: [`github.com/sudogeeker/ai-route`](https://github.com/sudogeeker/ai-route) (`internal/warp`)
- Adapted location: `internal/providers/opencode/warp`
- License: MIT
