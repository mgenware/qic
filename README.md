# qic

qic (Quick Image Conversion) converts files to common image formats using
opinionated settings, powered by ImageMagick.

## Prerequisites

- ImageMagick 7 executable `magick` must be in system `PATH`.
- The `avifenc` executable must be in `PATH` when using `-screen`.

## Supported formats

| Format | Settings                             |
| ------ | ------------------------------------ |
| `webp` | Lossless, maximum compression effort |
| `jxl`  | Lossless, maximum compression effort |
| `png`  | Lossless, maximum compression effort |
| `avif` | 10-bit, speed 2; quality 62 by default, `-q` overrides; `-screen` enables screenshot settings |
| `jpeg` | Maximum compression effort; quality 85 by default, `-q` overrides |

WebP and JPEG XL use `-quality 100` for lossless encoding, with
`webp:method=6` for WebP and `jxl:effort=9` for JPEG XL. PNG uses
`png:compression-level=9` and adaptive filtering (`png:compression-filter=5`).
AVIF uses `heic:speed=2` (equivalent to `avifenc -s 2`) and 10-bit output.
JPEG uses optimized coding (`jpeg:optimize-coding=true`) for maximum
compression effort. Maximum effort can make conversion slower.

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
Usage: qic [-screen] [-size geometry] [-q quality] [-to format] <input> [output]

Formats:
  webp  lossless WebP, maximum standard compression effort
  jxl   lossless JPEG XL, maximum standard compression effort
  png   lossless PNG, maximum standard compression effort
  avif  10-bit AVIF, speed 2, default quality 62; use -screen for screenshots
  jpeg  JPEG, maximum compression effort, default quality 85; use -q to override

Requires ImageMagick 7's magick in PATH with support for the selected format.
Optional -to format selects the output format; otherwise each input's format
is inferred from its extension (including .jpg for JPEG).
Optional -size geometry (e.g. 100x, x100, 100x100) is passed to magick -resize
with > appended to fit the specified dimensions without ever upscaling.
Optional -q quality (0-100) applies only to AVIF and JPEG, overriding the
default quality of 62 for AVIF and 85 for JPEG.
Optional -screen applies only to AVIF. It uses avifenc with 4:4:4 chroma,
10-bit depth, quality 75 by default, speed 2, and tune=iq (falling back to
tune=ssim when the encoder rejects tune=iq). The mode requires avifenc.
An explicit -q overrides the screenshot quality default.

Input is a file or a glob pattern. Quote glob patterns to prevent shell expansion.
Use **/ to match zero or more directory levels (without following symlinked directories).
By default, output files are saved alongside their inputs. If specified,
output may be an existing directory or, for one input, a file path.
The output file's parent directory must already exist.
```

Without `-to`, each output keeps its input's extension. Inputs with unsupported
extensions require `-to`. Output paths never overwrite an input; use `-size`,
`-q` (for JPEG or AVIF), or a different output directory when keeping the format.
An explicit output file path is used as written, without adding option suffixes.
The output format still comes from `-to` or the input extension, not the output
extension. Multiple inputs require an existing output directory.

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

# Convert to AVIF with quality 80 instead of the default 62.
qic -q 80 -to avif photo.png

# Convert a screenshot to 10-bit 4:4:4 AVIF with screenshot-focused settings.
qic -screen -to avif screenshot.png

# Resize and convert to JPEG with quality 85 (the default).
qic -size 100x100 -q 85 -to jpeg photo.png converted/
```
