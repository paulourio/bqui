# Third-party notices

bqui embeds the following third-party assets in its binary. They are vendored
in this repository under `internal/editor/web` (gzip-compressed) and refreshed
only by maintainers with `make update-assets` (`tools/fetchassets`), which
verifies each release against a pinned digest. Builds never download them. The
full license texts are vendored alongside the assets.

## Monaco Editor 0.57.0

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

## Go modules

Go dependencies are listed in `go.mod`; their licenses are distributed with
their source (see `go mod download -json` for module locations).
