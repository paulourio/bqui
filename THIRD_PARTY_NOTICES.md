# Third-party notices

bqui embeds the following third-party assets in its binary. They are vendored
in this repository under `internal/editor/web` (gzip-compressed) and refreshed
only by maintainers with `make update-assets` (`tools/fetchassets`), which
verifies each release against a pinned digest. Builds never download them. The
full license texts are vendored alongside the assets.

## Monaco Editor 0.58.0

- Source: https://github.com/microsoft/monaco-editor (npm `monaco-editor`)
- License: MIT, Copyright (c) Microsoft Corporation
- Full text: `internal/editor/web/monaco/LICENSE`; bundled third-party
  components are listed in `internal/editor/web/monaco/ThirdPartyNotices.txt`

## Fira Code 6.2

- Copyright (c) 2014, The Fira Code Project Authors
  (https://github.com/tonsky/FiraCode), licensed under the
  SIL Open Font License, Version 1.1. Full text: `internal/editor/web/fonts/LICENSE`.
- The Regular and Bold WOFF2 files of the release are used unmodified and
  embedded only for rendering the editor, under a private CSS family name.
  They are not sold separately.

## Chart palettes

The files `internal/colorscale/palette.go` and `internal/theme/builtin.go`
hold colour values from three published palettes. No code or files from
them are included. The series colours keep the published values on both
themes, except Okabe–Ito black, which the dark theme draws as light grey.
A series colour below 3:1 contrast against the plot background is drawn
with an edge in a darker or lighter shade of its hue. The default
colour-scale stops are Tableau 10's green, yellow and red; the dark theme
darkens them for white text.

- Tableau 10, by Tableau Software, with the hex values Tableau publishes
  for its default categorical palette.
- Okabe–Ito, from Masataka Okabe and Kei Ito, "Color Universal Design
  (CUD): How to make figures and presentations that are friendly to
  colorblind people" (2008), https://jfly.uni-koeln.de/color/.
- Tol Muted, from Paul Tol, "Colour Schemes", SRON technical note
  SRON/EPS/TN/09-002 (https://personal.sron.nl/~pault/).

## Go modules

Go dependencies are listed in `go.mod`; their licenses are distributed with
their source (see `go mod download -json` for module locations).

The Help window renders the bundled docs (README.md, docs/help.md,
docs/keybindings.md, docs/settings.md) with goldmark:

- goldmark v1.8.7: https://github.com/yuin/goldmark
- License: MIT, Copyright (c) 2019 Yusuke Inuzuka
