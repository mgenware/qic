package main

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func installFakeEncoder(t *testing.T, name, script string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake encoders use shell scripts")
	}
	bin := t.TempDir()
	path := filepath.Join(bin, name)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
}

func installFakeScreenEncoders(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("fake encoders use shell scripts")
	}
	bin := t.TempDir()
	scripts := map[string]string{
		"magick": `printf '%s\n' "$@" >> "$MAGICK_LOG"
for output do :; done
printf converted > "$output"
`,
		"avifenc": `printf '%s\n' "$@" >> "$AVIFENC_LOG"
case " $* " in
  *"tune=iq"*)
    if [ "$REJECT_IQ" = "1" ]; then
      printf 'Unsupported encoder parameter: tune=iq\n' >&2
      exit 1
    fi
    ;;
esac
for output do :; done
printf converted > "$output"
`,
	}
	for name, script := range scripts {
		path := filepath.Join(bin, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\n"+script), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

const fakeMagick = "for output do :; done\nprintf converted > \"$output\"\n"

func TestRunConversions(t *testing.T) {
	tests := []struct {
		format string
		flags  []string
	}{
		{"webp", []string{"-quality", "100", "-define", "webp:lossless=true", "-define", "webp:exact=true", "-define", "webp:method=6"}},
		{"jxl", []string{"-quality", "100", "-define", "jxl:effort=9"}},
		{"png", []string{"-define", "png:compression-level=9", "-define", "png:compression-filter=5"}},
		{"avif", []string{"-quality", "62", "-depth", "10", "-define", "heic:bit-depth=10", "-define", "heic:speed=2"}},
		{"jpeg", []string{"-quality", "85", "-define", "jpeg:optimize-coding=true"}},
	}
	for _, tt := range tests {
		t.Run(tt.format, func(t *testing.T) {
			installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" >> \"$QIC_LOG\"\n"+fakeMagick)
			dir := t.TempDir()
			log := filepath.Join(dir, "args.log")
			t.Setenv("QIC_LOG", log)
			input := filepath.Join(dir, "photo.source")
			outputName := "photo." + tt.format
			if tt.format == "avif" {
				outputName = "photo_q62.avif"
			} else if tt.format == "jpeg" {
				outputName = "photo_q85.jpeg"
			}
			output := filepath.Join(dir, outputName)
			writeFile(t, input, "source")
			writeFile(t, output, "old")

			var stderr bytes.Buffer
			if err := run([]string{"-to", tt.format, input}, io.Discard, &stderr); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, output); got != "converted" {
				t.Fatalf("output = %q", got)
			}
			if got := readFile(t, input); got != "source" {
				t.Fatalf("input changed: %q", got)
			}
			args := strings.Split(strings.TrimSpace(readFile(t, log)), "\n")
			if len(args) != len(tt.flags)+2 || args[0] != input || !reflect.DeepEqual(args[1:len(args)-1], tt.flags) {
				t.Fatalf("unexpected encoder arguments: %q", args)
			}
		})
	}
}

func TestConversionReports(t *testing.T) {
	installFakeEncoder(t, "magick", `for output do :; done
case "$1" in
  *decrease.png) printf '%088d' 0 > "$output" ;;
  *increase.png) printf '%0105d' 0 > "$output" ;;
  *unchanged.png) printf '%0100d' 0 > "$output" ;;
  *small.png) printf '%0999d' 0 > "$output" ;;
  *empty.png) printf converted > "$output" ;;
esac
`)
	dir := t.TempDir()
	for _, file := range []struct {
		name string
		size int
	}{
		{"decrease.png", 100},
		{"empty.png", 0},
		{"increase.png", 100},
		{"small.png", 1000},
		{"unchanged.png", 100},
	} {
		writeFile(t, filepath.Join(dir, file.name), strings.Repeat("x", file.size))
	}

	var stdout, stderr bytes.Buffer
	if err := run([]string{"-to", "jxl", filepath.Join(dir, "*.png")}, &stdout, &stderr); err != nil {
		t.Fatalf("%v: %s", err, &stderr)
	}
	want := "\x1b[32m-12%\x1b[0m " + filepath.Join(dir, "decrease.jxl") + "\n" +
		"n/a " + filepath.Join(dir, "empty.jxl") + "\n" +
		"\x1b[31m+5%\x1b[0m " + filepath.Join(dir, "increase.jxl") + "\n" +
		"\x1b[32m-0%\x1b[0m " + filepath.Join(dir, "small.jxl") + "\n" +
		"0% " + filepath.Join(dir, "unchanged.jxl") + "\n"
	if got := stdout.String(); got != want {
		t.Fatalf("report = %q, want %q", got, want)
	}
}

func TestReportWriteFailure(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	writeFile(t, input, "source")
	reader, writer := io.Pipe()
	if err := reader.Close(); err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	err := run([]string{"-destroy", "-to", "webp", input}, writer, &bytes.Buffer{})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("error = %v, want closed pipe", err)
	}
	if got := readFile(t, filepath.Join(dir, "input.webp")); got != "converted" {
		t.Fatalf("output = %q", got)
	}
	if got := readFile(t, input); got != "source" {
		t.Fatalf("input changed after report failure: %q", got)
	}
}

func TestQualityArguments(t *testing.T) {
	for _, format := range []string{"avif", "jpeg"} {
		for _, quality := range []string{"0", "80", "100"} {
			t.Run(format+"/"+quality, func(t *testing.T) {
				installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" > \"$QIC_LOG\"\n"+fakeMagick)
				dir := t.TempDir()
				log := filepath.Join(dir, "args.log")
				t.Setenv("QIC_LOG", log)
				input := filepath.Join(dir, "input.png")
				writeFile(t, input, "source")
				if err := run([]string{"-q", quality, "-size", "100x", "-to", format, input}, io.Discard, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				args := strings.Split(strings.TrimSpace(readFile(t, log)), "\n")
				want := []string{input, "-resize", "100x>", "-quality", quality}
				if format == "avif" {
					want = append(want, "-depth", "10", "-define", "heic:bit-depth=10", "-define", "heic:speed=2")
				} else {
					want = append(want, "-define", "jpeg:optimize-coding=true")
				}
				if len(args) != len(want)+1 || !reflect.DeepEqual(args[:len(want)], want) {
					t.Fatalf("unexpected quality arguments: %q", args)
				}
			})
		}
	}
}

func TestSizeCapQualityRetry(t *testing.T) {
	installFakeEncoder(t, "magick", `printf '%s\n' "$@" >> "$QIC_LOG"
printf '%s\n' '---' >> "$QIC_LOG"
quality=
previous=
for arg do
  if [ "$previous" = "-quality" ]; then quality=$arg; fi
  previous=$arg
  output=$arg
done
if [ "$quality" = "80" ]; then
  i=0
  while [ "$i" -lt 1001 ]; do printf x; i=$((i + 1)); done > "$output"
else
  printf small > "$output"
fi
`)
	dir := t.TempDir()
	log := filepath.Join(dir, "args.log")
	t.Setenv("QIC_LOG", log)
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")

	var stderr bytes.Buffer
	args := []string{"-scale", "1/3", "-q", "80", "-size-cap-q", "1:62", "-to", "jpeg", input}
	if err := run(args, io.Discard, &stderr); err != nil {
		t.Fatalf("run: %v: %s", err, &stderr)
	}
	output := filepath.Join(dir, "photo_x0.3_q80.jpeg")
	if got := readFile(t, output); got != "small" {
		t.Fatalf("output after retry = %q", got)
	}
	if !strings.Contains(stderr.String(), "retrying with -q 62") {
		t.Fatalf("missing retry report: %q", stderr.String())
	}

	logContents := strings.TrimSpace(strings.TrimSuffix(readFile(t, log), "---\n"))
	calls := strings.Split(logContents, "\n---\n")
	if len(calls) != 2 {
		t.Fatalf("encoder calls = %d, want 2: %q", len(calls), calls)
	}
	first, second := strings.Split(calls[0], "\n"), strings.Split(calls[1], "\n")
	if len(first) != len(second) || first[0] != input || second[0] != input {
		t.Fatalf("unexpected retry arguments: first=%q second=%q", first, second)
	}
	qualityIndex := -1
	for i := 1; i < len(first)-1; i++ {
		if first[i-1] == "-quality" {
			qualityIndex = i
			break
		}
	}
	if qualityIndex < 0 || first[qualityIndex] != "80" || second[qualityIndex] != "62" {
		t.Fatalf("unexpected quality arguments: first=%q second=%q", first, second)
	}
	for i := range first {
		if i == qualityIndex || i == len(first)-1 {
			continue
		}
		if first[i] != second[i] {
			t.Fatalf("non-quality arguments changed at %d: first=%q second=%q", i, first, second)
		}
	}
	if !strings.HasSuffix(first[len(first)-1], ".jpeg") || !strings.HasSuffix(second[len(second)-1], ".jpeg") {
		t.Fatalf("unexpected output arguments: first=%q second=%q", first[len(first)-1], second[len(second)-1])
	}
}

func TestSizeCapQualityDoesNotRetryAtLimit(t *testing.T) {
	installFakeEncoder(t, "magick", `printf '%s\n' "$@" >> "$QIC_LOG"
for output do :; done
i=0
while [ "$i" -lt 1000 ]; do printf x; i=$((i + 1)); done > "$output"
`)
	dir := t.TempDir()
	log := filepath.Join(dir, "args.log")
	t.Setenv("QIC_LOG", log)
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")

	var stderr bytes.Buffer
	if err := run([]string{"-q", "80", "-size-cap-q", "1:62", "-to", "jpeg", input}, io.Discard, &stderr); err != nil {
		t.Fatalf("run: %v: %s", err, &stderr)
	}
	output := filepath.Join(dir, "photo_q80.jpeg")
	info, err := os.Stat(output)
	if err != nil || info.Size() != 1000 {
		t.Fatalf("output size = %v, error = %v; want exactly 1000 bytes", info, err)
	}
	if strings.Count(readFile(t, log), "-quality\n") != 1 {
		t.Fatalf("unexpected retry at cap: %q", readFile(t, log))
	}
	if strings.Contains(stderr.String(), "retrying") {
		t.Fatalf("unexpected retry report: %q", stderr.String())
	}
}

func TestScreenAVIFConversion(t *testing.T) {
	tests := []struct {
		name         string
		flags        []string
		quality      string
		output       string
		rejectIQ     bool
		wantFallback bool
	}{
		{"default settings", []string{"-screen", "-size", "100x", "-to", "avif"}, "75", "input_100x_q75.avif", false, false},
		{"scale", []string{"-screen", "-scale", "1/3", "-to", "avif"}, "75", "input_x0.3_q75.avif", false, false},
		{"quality override", []string{"-screen", "-q", "80", "-to", "avif"}, "80", "input_q80.avif", false, false},
		{"no suffix", []string{"-no-suffix", "-screen", "-size", "100x", "-to", "avif"}, "75", "input.avif", false, false},
		{"fallback tune", []string{"-screen", "-to", "avif"}, "75", "input_q75.avif", true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			installFakeScreenEncoders(t)
			dir := t.TempDir()
			magickLog := filepath.Join(dir, "magick.log")
			avifencLog := filepath.Join(dir, "avifenc.log")
			t.Setenv("MAGICK_LOG", magickLog)
			t.Setenv("AVIFENC_LOG", avifencLog)
			if tt.rejectIQ {
				t.Setenv("REJECT_IQ", "1")
			}
			input := filepath.Join(dir, "input.png")
			writeFile(t, input, "source")

			args := append(append([]string{}, tt.flags...), input)
			var stderr bytes.Buffer
			if err := run(args, io.Discard, &stderr); err != nil {
				t.Fatalf("run: %v: %s", err, &stderr)
			}
			if got := readFile(t, filepath.Join(dir, tt.output)); got != "converted" {
				t.Fatalf("output = %q", got)
			}
			if got := readFile(t, input); got != "source" {
				t.Fatalf("input changed: %q", got)
			}
			magickArgs := strings.Split(strings.TrimSpace(readFile(t, magickLog)), "\n")
			if len(magickArgs) < 2 || magickArgs[0] != input || !strings.HasSuffix(magickArgs[len(magickArgs)-1], ".png") {
				t.Fatalf("unexpected preprocessing arguments: %q", magickArgs)
			}
			if strings.Contains(strings.Join(tt.flags, " "), "-size") &&
				!reflect.DeepEqual(magickArgs[:2], []string{input, "-resize"}) {
				t.Fatalf("missing resize arguments: %q", magickArgs)
			}
			if strings.Contains(strings.Join(tt.flags, " "), "-scale") &&
				!strings.Contains(strings.Join(magickArgs, "\n"), "-resize\n33.333333%\n") {
				t.Fatalf("missing scale arguments: %q", magickArgs)
			}

			avifencArgs := strings.Split(strings.TrimSpace(readFile(t, avifencLog)), "\n")
			calls := 1
			if tt.wantFallback {
				calls = 2
				if !strings.Contains(stderr.String(), "retrying with tune=ssim") {
					t.Fatalf("missing fallback report: %q", stderr.String())
				}
			}
			const argsPerCall = 12
			if len(avifencArgs) != calls*argsPerCall {
				t.Fatalf("encoder arguments = %q, want %d arguments", avifencArgs, calls*argsPerCall)
			}
			for i := 0; i < calls; i++ {
				offset := i * argsPerCall
				tune := "tune=iq"
				if i == 1 {
					tune = "tune=ssim"
				}
				want := []string{"-y", "444", "-d", "10", "-q", tt.quality, "-s", "0", "-a", tune}
				if !reflect.DeepEqual(avifencArgs[offset:offset+len(want)], want) {
					t.Fatalf("encoder arguments = %q, want prefix %q", avifencArgs[offset:offset+len(want)], want)
				}
				if !strings.HasSuffix(avifencArgs[offset+len(want)], ".png") ||
					!strings.HasSuffix(avifencArgs[offset+len(want)+1], ".avif") {
					t.Fatalf("unexpected encoder input/output: %q", avifencArgs[offset+len(want):offset+argsPerCall])
				}
			}
		})
	}
}

func TestSizeArguments(t *testing.T) {
	for _, format := range []string{"webp", "jxl", "png"} {
		for _, size := range []string{"100x", "x100", "100x100"} {
			t.Run(format+"/"+size, func(t *testing.T) {
				installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" > \"$QIC_LOG\"\n"+fakeMagick)
				dir := t.TempDir()
				log := filepath.Join(dir, "args.log")
				t.Setenv("QIC_LOG", log)
				input := filepath.Join(dir, "input.source")
				writeFile(t, input, "source")
				if err := run([]string{"-size", size, "-to", format, input}, io.Discard, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				args := strings.Split(strings.TrimSpace(readFile(t, log)), "\n")
				if len(args) < 3 || !reflect.DeepEqual(args[:3], []string{input, "-resize", size + ">"}) {
					t.Fatalf("unexpected resize arguments: %q", args)
				}
			})
		}
	}
}

func TestOutputNamesIncludeOptions(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")

	tests := []struct {
		name   string
		args   []string
		output string
	}{
		{"size", []string{"-size", "100x", "-to", "webp", input}, "photo_100x.webp"},
		{"scale", []string{"-scale", "1/3", "-to", "webp", input}, "photo_x0.3.webp"},
		{"size and quality", []string{"-size", "100x100", "-q", "85", "-to", "jpeg", input}, "photo_100x100_q85.jpeg"},
		{"quality only", []string{"-q", "85", "-to", "avif", input}, "photo_q85.avif"},
		{"format only", []string{"-to", "webp", input}, "photo.webp"},
		{"inferred format", []string{"-size", "100x", input}, "photo_100x.png"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := run(tt.args, io.Discard, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, filepath.Join(dir, tt.output)); got != "converted" {
				t.Fatalf("output = %q", got)
			}
		})
	}
}

func TestScaleArgumentForms(t *testing.T) {
	installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" > \"$QIC_LOG\"\n"+fakeMagick)
	dir := t.TempDir()
	log := filepath.Join(dir, "args.log")
	t.Setenv("QIC_LOG", log)
	input := filepath.Join(dir, "photo.source")
	writeFile(t, input, "source")

	for _, tt := range []struct {
		name       string
		value      string
		percentage string
		suffix     string
	}{
		{"decimal", "0.5", "50%", "x0.5"},
		{"ratio", "1/3", "33.333333%", "x0.3"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := run([]string{"-scale", tt.value, "-to", "png", input}, io.Discard, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, filepath.Join(dir, "photo_"+tt.suffix+".png")); got != "converted" {
				t.Fatalf("output = %q", got)
			}
			if args := readFile(t, log); !strings.Contains(args, "-resize\n"+tt.percentage+"\n") {
				t.Fatalf("resize arguments = %q, want percentage %q", args, tt.percentage)
			}
		})
	}
}

func TestNoSuffix(t *testing.T) {
	installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" > \"$QIC_LOG\"\n"+fakeMagick)
	dir := t.TempDir()
	log := filepath.Join(dir, "args.log")
	t.Setenv("QIC_LOG", log)
	input := filepath.Join(dir, "photo.PNG")
	writeFile(t, input, "source")
	outdir := filepath.Join(dir, "out")
	if err := os.Mkdir(outdir, 0o700); err != nil {
		t.Fatal(err)
	}

	for _, tt := range []struct {
		name       string
		args       []string
		output     string
		encoderArg string
	}{
		{"size and quality", []string{"-no-suffix", "-size", "100x", "-q", "80", "-to", "jpeg", input}, filepath.Join(dir, "photo.jpeg"), "-resize\n100x>\n-quality\n80\n"},
		{"scale", []string{"-no-suffix", "-scale", "1/3", "-to", "jpeg", input}, filepath.Join(dir, "photo.jpeg"), "-resize\n33.333333%\n"},
		{"default quality", []string{"-no-suffix", "-to", "avif", input}, filepath.Join(dir, "photo.avif"), "-quality\n62\n"},
		{"inferred extension", []string{"-no-suffix", "-size", "100x", input, outdir}, filepath.Join(outdir, "photo.PNG"), "-resize\n100x>\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := run(tt.args, io.Discard, &bytes.Buffer{}); err != nil {
				t.Fatal(err)
			}
			if got := readFile(t, tt.output); got != "converted" {
				t.Fatalf("output = %q", got)
			}
			if args := readFile(t, log); !strings.Contains(args, tt.encoderArg) {
				t.Fatalf("encoder arguments = %q, want %q", args, tt.encoderArg)
			}
		})
	}
	if got := readFile(t, input); got != "source" {
		t.Fatalf("input changed: %q", got)
	}
}

func TestInferredFormats(t *testing.T) {
	installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" >> \"$QIC_LOG\"\n"+fakeMagick)
	dir := t.TempDir()
	log := filepath.Join(dir, "args.log")
	t.Setenv("QIC_LOG", log)
	for _, name := range []string{"a.PNG", "b.jpg", "c.jpeg", "d.webp", "e.jxl", "f.avif"} {
		writeFile(t, filepath.Join(dir, name), "source")
	}
	if err := run([]string{"-size", "100x", filepath.Join(dir, "*.*")}, io.Discard, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a_100x.PNG", "b_100x_q85.jpg", "c_100x_q85.jpeg", "d_100x.webp", "e_100x.jxl", "f_100x_q62.avif"} {
		if got := readFile(t, filepath.Join(dir, name)); got != "converted" {
			t.Fatalf("%s = %q", name, got)
		}
	}
	args := readFile(t, log)
	for _, option := range []string{"png:compression-level=9", "webp:lossless=true", "jxl:effort=9"} {
		if !strings.Contains(args, option) {
			t.Errorf("missing %q in encoder arguments: %q", option, args)
		}
	}
}

func TestInferredFormatQualityAndValidation(t *testing.T) {
	installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" >> \"$QIC_LOG\"\n"+fakeMagick)
	dir := t.TempDir()
	log := filepath.Join(dir, "encoder.log")
	t.Setenv("QIC_LOG", log)
	jpg := filepath.Join(dir, "photo.jpg")
	writeFile(t, jpg, "source")
	if err := run([]string{"-q", "80", jpg}, io.Discard, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, filepath.Join(dir, "photo_q80.jpg")); got != "converted" {
		t.Fatalf("output = %q", got)
	}
	if args := readFile(t, log); !strings.Contains(args, "-quality\n80\n") {
		t.Fatalf("missing JPEG quality in encoder arguments: %q", args)
	}

	mixed := t.TempDir()
	writeFile(t, filepath.Join(mixed, "a.jpg"), "source")
	writeFile(t, filepath.Join(mixed, "b.png"), "source")
	err := run([]string{"-q", "80", filepath.Join(mixed, "*")}, io.Discard, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "-q is only supported") {
		t.Fatalf("mixed quality error = %v", err)
	}
	if _, err := os.Stat(filepath.Join(mixed, "a_q80.jpg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected output from invalid batch: %v", err)
	}
	unknown := filepath.Join(mixed, "c.gif")
	writeFile(t, unknown, "source")
	err = run([]string{"-size", "100x", unknown}, io.Discard, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "cannot infer supported output format") {
		t.Fatalf("unknown format error = %v", err)
	}
}

func TestGlobAndOutputDirectory(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.png", "b.png"} {
		writeFile(t, filepath.Join(dir, name), "source")
	}
	if err := run([]string{"-to", "webp", filepath.Join(dir, "*.png"), out}, io.Discard, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"a.webp", "b.webp"} {
		if got := readFile(t, filepath.Join(out, name)); got != "converted" {
			t.Fatalf("%s = %q", name, got)
		}
	}
}

func TestRecursiveGlob(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	for _, name := range []string{"root.webp", "child/one.webp", "child/deep/two.webp", "special[1]/three.webp", "special[1]/star*/four.webp", "child/ignore.png"} {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		writeFile(t, path, "source")
	}
	if err := os.Symlink(filepath.Join(dir, "child"), filepath.Join(dir, "linked")); err != nil {
		t.Fatal(err)
	}

	for _, pattern := range []string{
		filepath.Join(dir, "**", "*.webp"),
		filepath.Join(dir, "**", "**", "*.webp"),
	} {
		inputs, err := findInputs(pattern)
		if err != nil {
			t.Fatal(err)
		}
		if len(inputs) != 5 {
			t.Fatalf("pattern %q matched %v, want 5 files", pattern, inputs)
		}
		if err := run([]string{"-to", "jxl", pattern}, io.Discard, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"root.jxl", "child/one.jxl", "child/deep/two.jxl", "special[1]/three.jxl", "special[1]/star*/four.jxl"} {
		if got := readFile(t, filepath.Join(dir, name)); got != "converted" {
			t.Fatalf("%s = %q", name, got)
		}
	}

	inputs, err := findInputs(filepath.Join(dir, "special*", "**", "*.webp"))
	if err != nil || len(inputs) != 2 {
		t.Fatalf("wildcard prefix: inputs = %q, error = %v", inputs, err)
	}
	for _, pattern := range []string{filepath.Join(dir, "**", "*.missing"), filepath.Join(dir, "**", "[")} {
		if _, err := findInputs(pattern); err == nil {
			t.Fatalf("expected error for %q", pattern)
		}
	}
}

func TestSingleInputOutputDirectory(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	if err := os.Mkdir(out, 0o700); err != nil {
		t.Fatal(err)
	}
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")
	for _, selection := range []string{input, filepath.Join(dir, "*.png")} {
		if err := run([]string{"-to", "webp", selection, out}, io.Discard, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, filepath.Join(out, "photo.webp")); got != "converted" {
			t.Fatalf("output = %q", got)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "photo.webp")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected output alongside input: %v", err)
	}
}

func TestSingleInputOutputFile(t *testing.T) {
	installFakeEncoder(t, "magick", "printf '%s\\n' \"$@\" > \"$QIC_LOG\"\n"+fakeMagick)
	dir := t.TempDir()
	t.Setenv("QIC_LOG", filepath.Join(dir, "args.log"))
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")
	outdir := filepath.Join(dir, "android")
	if err := os.Mkdir(outdir, 0o700); err != nil {
		t.Fatal(err)
	}
	output := filepath.Join(outdir, "play.png")
	for _, selection := range []string{input, filepath.Join(dir, "*.png")} {
		var stdout bytes.Buffer
		if err := run([]string{"-size", "512", selection, output}, &stdout, &bytes.Buffer{}); err != nil {
			t.Fatal(err)
		}
		if got := readFile(t, output); got != "converted" {
			t.Fatalf("output = %q", got)
		}
		if !strings.HasSuffix(stdout.String(), " "+output+"\n") {
			t.Fatalf("report = %q", stdout.String())
		}
		if args := readFile(t, filepath.Join(dir, "args.log")); !strings.Contains(args, "-resize\n512>\n") {
			t.Fatalf("missing resize arguments: %q", args)
		}
	}
	if got := readFile(t, input); got != "source" {
		t.Fatalf("input changed: %q", got)
	}
}

func TestRunErrors(t *testing.T) {
	dir := t.TempDir()
	input := filepath.Join(dir, "photo.png")
	writeFile(t, input, "source")
	second := filepath.Join(dir, "photo.jpg")
	writeFile(t, second, "second")
	sameFormat := filepath.Join(dir, "already.webp")
	writeFile(t, sameFormat, "source")
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"usage", nil, "Usage:"},
		{"format", []string{"-to", "gif", input}, "unsupported format"},
		{"empty format", []string{"-to", "", input}, "unsupported format"},
		{"missing format", []string{"-to"}, "flag needs an argument"},
		{"missing input", []string{"-to", "webp", filepath.Join(dir, "*.missing")}, "no files match"},
		{"invalid glob", []string{"-to", "webp", filepath.Join(dir, "[")}, "invalid input glob"},
		{"directory input", []string{"-to", "webp", dir}, "not a regular file"},
		{"multiple output not directory", []string{"-to", "webp", filepath.Join(dir, "photo.*"), input}, "existing directory"},
		{"missing batch output directory", []string{"-to", "webp", filepath.Join(dir, "photo.*"), filepath.Join(dir, "missing")}, "existing directory"},
		{"missing output directory with separator", []string{"-to", "webp", input, filepath.Join(dir, "missing") + string(filepath.Separator)}, "existing directory"},
		{"explicit output is input", []string{"-to", "webp", input, input}, "would overwrite input"},
		{"colliding outputs", []string{"-to", "webp", filepath.Join(dir, "photo.*")}, "multiple inputs map"},
		{"overwrite input", []string{"-to", "webp", sameFormat, dir}, "would overwrite input"},
		{"png overwrite input", []string{"-to", "png", input}, "would overwrite input"},
		{"inferred overwrite input", []string{input}, "would overwrite input"},
		{"no suffix overwrite input", []string{"-no-suffix", "-size", "100x", input}, "would overwrite input"},
		{"no suffix colliding outputs", []string{"-no-suffix", "-size", "100x", "-to", "webp", filepath.Join(dir, "photo.*")}, "multiple inputs map"},
		{"empty output", []string{"-to", "webp", input, ""}, "output must not be empty"},
		{"missing size", []string{"-size"}, "flag needs an argument"},
		{"missing scale", []string{"-scale"}, "flag needs an argument"},
		{"zero scale", []string{"-scale", "0", input}, "scale must be a positive number or ratio"},
		{"zero ratio denominator", []string{"-scale", "1/0", input}, "scale must be a positive number or ratio"},
		{"invalid scale", []string{"-scale", "invalid", input}, "scale must be a positive number or ratio"},
		{"size and scale are mutually exclusive", []string{"-size", "100x", "-scale", "1/3", input}, "-size and -scale cannot be used together"},
		{"unknown flag", []string{"-unknown", "-to", "webp", input}, "flag provided but not defined"},
		{"missing quality", []string{"-q"}, "flag needs an argument"},
		{"missing size cap quality", []string{"-size-cap-q"}, "flag needs an argument"},
		{"invalid size cap format", []string{"-size-cap-q", "300", input}, "size-cap-q must be in the form"},
		{"invalid size cap size", []string{"-size-cap-q", "0:62", input}, "size-cap-q size must be a positive number"},
		{"invalid size cap quality", []string{"-size-cap-q", "300:101", input}, "size-cap-q quality must be an integer"},
		{"size cap only supports quality formats", []string{"-size-cap-q", "300:62", "-to", "webp", input}, "-size-cap-q is only supported for avif and jpeg"},
		{"empty quality", []string{"-q", "", "-to", "jpeg", input}, "quality must be an integer between 0 and 100"},
		{"negative quality", []string{"-q", "-1", "-to", "jpeg", input}, "quality must be an integer between 0 and 100"},
		{"screen only supports avif", []string{"-screen", "-to", "jpeg", input}, "-screen is only supported for avif"},
		{"quality too high", []string{"-q", "101", "-to", "avif", input}, "quality must be an integer between 0 and 100"},
		{"noninteger quality", []string{"-q", "80.5", "-to", "avif", input}, "quality must be an integer between 0 and 100"},
		{"nonnumeric quality", []string{"-q", "high", "-to", "jpeg", input}, "quality must be an integer between 0 and 100"},
		{"webp quality", []string{"-q", "80", "-to", "webp", input}, "-q is only supported for avif and jpeg"},
		{"jxl quality", []string{"-q", "100", "-to", "jxl", input}, "-q is only supported for avif and jpeg"},
		{"png quality", []string{"-q", "100", "-to", "png", input}, "-q is only supported for avif and jpeg"},
		{"inferred png quality", []string{"-q", "80", input}, "-q is only supported for avif and jpeg"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := run(tt.args, io.Discard, &bytes.Buffer{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestConversionFailurePreservesOutput(t *testing.T) {
	installFakeEncoder(t, "magick", "for output do :; done\nprintf incomplete > \"$output\"\nprintf 'encoder failed\\n' >&2\nexit 7\n")
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "input.webp")
	writeFile(t, input, "source")
	writeFile(t, output, "old")
	var stdout, stderr bytes.Buffer
	err := run([]string{"-destroy", "-to", "webp", input, dir}, &stdout, &stderr)
	if err == nil || !strings.Contains(stderr.String(), "encoder failed") {
		t.Fatalf("error = %v, stderr = %q", err, stderr.String())
	}
	if stdout.Len() != 0 {
		t.Fatalf("reported failed conversion: %q", stdout.String())
	}
	if got := readFile(t, output); got != "old" {
		t.Fatalf("output changed: %q", got)
	}
	if got := readFile(t, input); got != "source" {
		t.Fatalf("input changed after failed conversion: %q", got)
	}
	matches, err := filepath.Glob(filepath.Join(dir, ".qic-*"))
	if err != nil || len(matches) != 0 {
		t.Fatalf("temporary files = %q, error = %v", matches, err)
	}
}

func TestDestroyAfterSuccessfulConversion(t *testing.T) {
	installFakeEncoder(t, "magick", fakeMagick)
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	output := filepath.Join(dir, "input.webp")
	writeFile(t, input, "source")

	if err := run([]string{"-destroy", "-to", "webp", input}, io.Discard, &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, output); got != "converted" {
		t.Fatalf("output = %q", got)
	}
	if _, err := os.Stat(input); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("input still exists or stat failed: %v", err)
	}
}

func TestMissingEncoder(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	input := filepath.Join(t.TempDir(), "input.png")
	writeFile(t, input, "source")
	err := run([]string{"-to", "jxl", input}, io.Discard, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "magick is required") || !errors.Is(err, exec.ErrNotFound) {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestLiteralGlobCharacters(t *testing.T) {
	input := filepath.Join(t.TempDir(), "image[1].png")
	writeFile(t, input, "source")
	inputs, err := findInputs(input)
	if err != nil || len(inputs) != 1 || inputs[0] != input {
		t.Fatalf("inputs = %q, error = %v", inputs, err)
	}
}

func TestRealLossless(t *testing.T) {
	for _, format := range []string{"webp", "jxl", "png"} {
		t.Run(format, func(t *testing.T) {
			testRealLossless(t, format)
		})
	}
}

func testRealLossless(t *testing.T, format string) {
	t.Helper()
	magick, err := exec.LookPath("magick")
	if err != nil {
		t.Skip("ImageMagick 7 not installed")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 12, G: 34, B: 56, A: 0})
	img.SetNRGBA(1, 0, color.NRGBA{R: 78, G: 90, B: 123, A: 200})
	f, err := os.Create(input)
	if err != nil {
		t.Fatal(err)
	}
	if err := png.Encode(f, img); err != nil {
		f.Close()
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	outdir := filepath.Join(dir, "out")
	if err := os.Mkdir(outdir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-to", format, input, outdir}, io.Discard, &stderr); err != nil {
		t.Fatalf("%v: %s", err, &stderr)
	}
	decodedPath := filepath.Join(dir, "decoded.png")
	cmd := exec.Command(magick, filepath.Join(outdir, "input."+format), decodedPath)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("decode: %v: %s", err, output)
	}
	f, err = os.Open(decodedPath)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	decoded, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	for x := 0; x < 2; x++ {
		got := color.NRGBAModel.Convert(decoded.At(x, 0)).(color.NRGBA)
		if want := img.NRGBAAt(x, 0); got != want {
			t.Errorf("pixel %d = %v, want %v", x, got, want)
		}
	}
}

func TestAVIFBitDepth(t *testing.T) {
	magick, err := exec.LookPath("magick")
	if err != nil {
		t.Skip("ImageMagick 7 not installed")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	if output, err := exec.Command(magick, "-size", "32x32", "xc:red", "-depth", "8", input).CombinedOutput(); err != nil {
		t.Fatalf("create input: %v: %s", err, output)
	}

	var stderr bytes.Buffer
	if err := run([]string{"-to", "avif", input}, io.Discard, &stderr); err != nil {
		t.Fatalf("%v: %s", err, &stderr)
	}
	output, err := exec.Command(magick, "identify", "-format", "%z", filepath.Join(dir, "input_q62.avif")).CombinedOutput()
	if err != nil {
		t.Fatalf("identify output: %v: %s", err, output)
	}
	if string(output) != "10" {
		t.Fatalf("AVIF bit depth = %q, want 10", output)
	}
}

func TestRealScreenAVIFConfig(t *testing.T) {
	magick, magickErr := exec.LookPath("magick")
	_, avifencErr := exec.LookPath("avifenc")
	avifdec, avifdecErr := exec.LookPath("avifdec")
	if magickErr != nil || avifencErr != nil || avifdecErr != nil {
		t.Skip("ImageMagick, avifenc, and avifdec are required")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "screenshot.png")
	if output, err := exec.Command(magick, "-size", "32x32", "xc:red", input).CombinedOutput(); err != nil {
		t.Fatalf("create input: %v: %s", err, output)
	}

	var stderr bytes.Buffer
	if err := run([]string{"-screen", "-to", "avif", input}, io.Discard, &stderr); err != nil {
		t.Fatalf("%v: %s", err, &stderr)
	}
	outputPath := filepath.Join(dir, "screenshot_q75.avif")
	output, err := exec.Command(avifdec, "--info", outputPath).CombinedOutput()
	if err != nil {
		t.Fatalf("inspect AVIF: %v: %s", err, output)
	}
	for _, setting := range []string{"Bit Depth      : 10", "Format         : YUV444"} {
		if !strings.Contains(string(output), setting) {
			t.Errorf("AVIF info missing %q:\n%s", setting, output)
		}
	}
}

func TestRealResize(t *testing.T) {
	magick, err := exec.LookPath("magick")
	if err != nil {
		t.Skip("ImageMagick 7 not installed")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "input.png")
	if output, err := exec.Command(magick, "-size", "200x100", "xc:red", input).CombinedOutput(); err != nil {
		t.Fatalf("create input: %v: %s", err, output)
	}
	tests := []struct {
		size string
		want string
	}{
		{"100x", "100x50"},
		{"x25", "50x25"},
		{"100x100", "100x50"},
		{"400x", "200x100"},
		{"x400", "200x100"},
		{"400x400", "200x100"},
		{"400x50", "100x50"},
	}
	for _, format := range []string{"webp", "jxl", "png", "avif", "jpeg"} {
		for _, tt := range tests {
			t.Run(format+"/"+tt.size, func(t *testing.T) {
				var stderr bytes.Buffer
				args := []string{"-size", tt.size}
				if format == "avif" || format == "jpeg" {
					args = append(args, "-q", "80")
				}
				args = append(args, "-to", format, input)
				if err := run(args, io.Discard, &stderr); err != nil {
					t.Fatalf("%v: %s", err, &stderr)
				}
				name := "input_" + tt.size
				if format == "avif" || format == "jpeg" {
					name += "_q80"
				}
				output, err := exec.Command(magick, "identify", "-format", "%wx%h", filepath.Join(dir, name+"."+format)).CombinedOutput()
				if err != nil {
					t.Fatalf("identify output: %v: %s", err, output)
				}
				if string(output) != tt.want {
					t.Fatalf("dimensions = %q, want %q", output, tt.want)
				}
			})
		}
	}
	t.Run("scale ratio", func(t *testing.T) {
		var stderr bytes.Buffer
		if err := run([]string{"-scale", "1/3", "-to", "png", input}, io.Discard, &stderr); err != nil {
			t.Fatalf("%v: %s", err, &stderr)
		}
		output, err := exec.Command(magick, "identify", "-format", "%wx%h", filepath.Join(dir, "input_x0.3.png")).CombinedOutput()
		if err != nil || string(output) != "67x33" {
			t.Fatalf("dimensions = %q, error = %v", output, err)
		}
	})
	t.Run("inferred png", func(t *testing.T) {
		var stderr bytes.Buffer
		if err := run([]string{"-size", "100x", input}, io.Discard, &stderr); err != nil {
			t.Fatalf("%v: %s", err, &stderr)
		}
		output, err := exec.Command(magick, "identify", "-format", "%wx%h", filepath.Join(dir, "input_100x.png")).CombinedOutput()
		if err != nil || string(output) != "100x50" {
			t.Fatalf("dimensions = %q, error = %v", output, err)
		}
	})
	t.Run("explicit output file", func(t *testing.T) {
		var stderr bytes.Buffer
		path := filepath.Join(dir, "custom.png")
		if err := run([]string{"-size", "100x", input, path}, io.Discard, &stderr); err != nil {
			t.Fatalf("%v: %s", err, &stderr)
		}
		output, err := exec.Command(magick, "identify", "-format", "%wx%h", path).CombinedOutput()
		if err != nil || string(output) != "100x50" {
			t.Fatalf("dimensions = %q, error = %v", output, err)
		}
	})
}
