# qic

qic (Quick Image Conversion) converts files to common image formats using
opinionated settings, powered by ImageMagick.

## Prerequisites

- ImageMagick 7 executable `magick` must be in system `PATH`.
- The `avifenc` executable must be in `PATH` when using `-screen`.

## Supported formats

| Format | Settings                                                                                                                                                                                              |
| ------ | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| `webp` | Lossless, maximum compression effort                                                                                                                                                                  |
| `jxl`  | Lossless, maximum compression effort                                                                                                                                                                  |
| `png`  | Lossless, maximum compression effort                                                                                                                                                                  |
| `avif` | 10-bit, speed 2; quality 62 by default, `-q` overrides.<br>`-screen`: 10-bit, 4:4:4 chroma, speed 0 (slowest), quality 75 by default (`-q` overrides), `tune=iq` (fallback to `tune=ssim`); requires `avifenc`. |
| `jpeg` | Maximum compression effort; quality 85 by default, `-q` overrides                                                                                                                                     |

## Installation

Install from the repository:

```sh
go install github.com/mgenware/qic@latest
```

Ensure Go's binary directory (`GOBIN`, or `GOPATH/bin` if `GOBIN` is unset)
is in your `PATH`. Alternatively, build from a local checkout with
`go build -o qic .`.

## Usage

```text
Usage: qic [-to format] [-size geometry] [-scale factor] [-q quality] [-size-cap-q size_kb:quality] [-screen] [-no-suffix] [-destroy] <input> [output]

Formats:
  webp  lossless WebP, maximum standard compression effort
  jxl   lossless JPEG XL, maximum standard compression effort
  png   lossless PNG, maximum standard compression effort
  avif  10-bit AVIF, speed 2, default quality 62; use -screen for screenshots
  jpeg  JPEG, maximum compression effort, default quality 85; use -q to override

Options:
  -to format      Select the output format. Otherwise, infer it from each
                  input's extension (including .jpg for JPEG).
  -size geometry  Fit within the given dimensions without upscaling, e.g.
                  100x, x100, or 100x100. Passed to magick -resize with >.
  -scale factor   Scale the image by a positive multiplier or ratio, e.g.
                  0.333 or 1/3. Cannot be used with -size.
  -q quality      Set AVIF or JPEG quality (0-100). Defaults: 62 for AVIF,
                  75 for AVIF with -screen, and 85 for JPEG.
  -size-cap-q size_kb:quality
                  If output exceeds size_kb (1 KB = 1000 bytes), retry once
                  with the specified AVIF or JPEG quality, e.g. 300:62.
  -screen         Use AVIF screenshot settings: 10-bit 4:4:4, speed 0 (slowest), and
                  quality 75 by default. Uses tune=iq, falling back to
                  tune=ssim if rejected. Requires avifenc.
  -no-suffix      Omit size and quality suffixes from generated output names.
                  Output paths must still not overwrite any input.
  -destroy        Delete each input after its conversion succeeds.

Arguments:
  input           A file or glob pattern. Quote patterns to prevent shell
                  expansion. **/ matches zero or more directory levels
                  without following symlinked directories.
  output          Optional existing directory or, for one input, a file path.
                  Defaults to saving alongside each input. A file path's
                  parent directory must already exist.

Requires ImageMagick 7's magick in PATH with support for the selected format.
```

## Examples

```sh
# Convert a PNG to WebP alongside the original.
qic -to webp photo.png

# Convert a WebP to lossless PNG.
qic -to png photo.webp

# Convert PNGs in photos/ to JPEG XL in converted/.
qic -to jxl 'photos/*.png' converted/

# Convert WebP files recursively to JPEG XL alongside their originals.
qic -to jxl 'photos/**/*.webp'

# Save a converted file in an existing output directory.
qic -to webp photo.png converted/

# Save a resized image to a specific file.
qic -size 512 photo.png converted/play.png

# Limit the output width to 100 pixels.
qic -size 100x photo.png

# Limit the output height to 100 pixels.
qic -size x100 -to jxl 'photos/*.png' converted/

# Fit the output within 100 by 100 pixels.
qic -size 100x100 -to webp photo.png

# Scale both dimensions to one third.
qic -scale 1/3 photo.png

# Delete the source after successfully converting it.
qic -destroy -to webp photo.png

# Convert to AVIF with quality 80 instead of the default 62.
qic -q 80 -to avif photo.png

# If the JPEG exceeds 300 KB, retry it with quality 62.
qic -q 85 -size-cap-q 300:62 -to jpeg photo.png

# Convert and resize without adding size or quality to the output name.
qic -no-suffix -size 100x -q 80 -to avif photo.png

# Convert a screenshot to 10-bit 4:4:4 AVIF with screenshot-focused settings.
qic -screen -to avif screenshot.png

# Resize and convert to JPEG with quality 85 (the default).
qic -size 100x100 -q 85 -to jpeg photo.png converted/
```
