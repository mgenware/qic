package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const usage = `Usage: qic [-size geometry] [-q quality] [-to format] <input> [output]

Formats:
  webp  lossless WebP, maximum standard compression effort
  jxl   lossless JPEG XL, maximum standard compression effort
  png   lossless PNG, maximum standard compression effort
  avif  10-bit AVIF, default quality 62; use -q to override
  jpeg  JPEG, default quality 85; use -q to override

Requires ImageMagick 7's magick in PATH with support for the selected format.
Optional -to format selects the output format; otherwise each input's format
is inferred from its extension (including .jpg for JPEG).
Optional -size geometry (e.g. 100x, x100, 100x100) is passed to magick -resize
with > appended to fit the specified dimensions without ever upscaling.
Optional -q quality (0-100) applies only to AVIF and JPEG, overriding the
default quality of 62 for AVIF and 85 for JPEG.

Input is a file or a glob pattern. Quote glob patterns to prevent shell expansion.
Use **/ to match zero or more directory levels (without following symlinked directories).
By default, output files are saved alongside their inputs. If specified,
output may be an existing directory or, for one input, a file path.
The output file's parent directory must already exist.
`

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "qic:", err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("qic", flag.ContinueOnError)
	flags.SetOutput(stderr)
	flags.Usage = func() { fmt.Fprint(stderr, usage) }
	size := flags.String("size", "", "maximum dimensions, resized without upscaling")
	format := ""
	flags.Func("to", "output format (default: input format)", func(value string) error {
		switch value {
		case "webp", "jxl", "png", "avif", "jpeg":
			format = value
			return nil
		default:
			return fmt.Errorf("unsupported format %q (expected webp, jxl, png, avif, or jpeg)", value)
		}
	})
	quality := ""
	flags.Func("q", "AVIF/JPEG quality (0-100; defaults: AVIF 62, JPEG 85)", func(value string) error {
		n, err := strconv.Atoi(value)
		if err != nil || n < 0 || n > 100 {
			return errors.New("quality must be an integer between 0 and 100")
		}
		quality = strconv.Itoa(n)
		return nil
	})
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	args = flags.Args()
	if len(args) < 1 || len(args) > 2 {
		return errors.New(usage)
	}

	inputs, err := findInputs(args[0])
	if err != nil {
		return err
	}
	output := ""
	if len(args) == 2 {
		if args[1] == "" {
			return errors.New("output must not be empty")
		}
		output = args[1]
	}
	formats := make([]string, len(inputs))
	qualities := make([]string, len(inputs))
	for i, input := range inputs {
		formats[i] = format
		if format == "" {
			formats[i] = strings.ToLower(strings.TrimPrefix(filepath.Ext(input), "."))
			if formats[i] == "jpg" {
				formats[i] = "jpeg"
			}
			switch formats[i] {
			case "webp", "jxl", "png", "avif", "jpeg":
			default:
				return fmt.Errorf("cannot infer supported output format from input %q; use -to", input)
			}
		}
		if quality != "" && formats[i] != "avif" && formats[i] != "jpeg" {
			return errors.New("-q is only supported for avif and jpeg; webp, jxl, and png are always lossless")
		}
		switch formats[i] {
		case "avif":
			qualities[i] = quality
			if qualities[i] == "" {
				qualities[i] = "62"
			}
		case "jpeg":
			qualities[i] = quality
			if qualities[i] == "" {
				qualities[i] = "85"
			}
		}
	}
	outputs, err := planOutputs(inputs, formats, format == "", output, *size, qualities)
	if err != nil {
		return err
	}
	encoder, err := exec.LookPath("magick")
	if err != nil {
		return fmt.Errorf("magick is required for image conversion: %w", err)
	}

	for i, input := range inputs {
		inputInfo, err := os.Stat(input)
		if err != nil {
			return fmt.Errorf("inspect input %q: %w", input, err)
		}
		encoderQuality := qualities[i]
		if formats[i] == "webp" || formats[i] == "jxl" {
			encoderQuality = "100"
		}
		if err := convert(encoder, formats[i], input, outputs[i], *size, encoderQuality, stderr); err != nil {
			return err
		}
		outputInfo, err := os.Stat(outputs[i])
		if err != nil {
			return fmt.Errorf("inspect output %q: %w", outputs[i], err)
		}
		change := "n/a"
		if inputInfo.Size() > 0 {
			difference := outputInfo.Size() - inputInfo.Size()
			switch {
			case difference < 0:
				change = fmt.Sprintf("\x1b[32m%+.0f%%\x1b[0m", float64(difference)*100/float64(inputInfo.Size()))
			case difference > 0:
				change = fmt.Sprintf("\x1b[31m%+.0f%%\x1b[0m", float64(difference)*100/float64(inputInfo.Size()))
			default:
				change = "0%"
			}
		}
		if _, err := fmt.Fprintf(stdout, "%s %s\n", change, outputs[i]); err != nil {
			return fmt.Errorf("report output %q: %w", outputs[i], err)
		}
	}
	return nil
}

func findInputs(pattern string) ([]string, error) {
	if pattern == "" {
		return nil, errors.New("input must not be empty")
	}

	var matches []string
	if _, err := os.Stat(pattern); err == nil {
		matches = []string{pattern}
	} else {
		if !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect input %q: %w", pattern, err)
		}
		var globErr error
		matches, globErr = globInputs(pattern)
		if globErr != nil {
			if errors.Is(globErr, filepath.ErrBadPattern) {
				return nil, fmt.Errorf("invalid input glob %q: %w", pattern, globErr)
			}
			return nil, fmt.Errorf("match input glob %q: %w", pattern, globErr)
		}
		if len(matches) == 0 {
			return nil, fmt.Errorf("no files match input %q", pattern)
		}
	}

	for i, match := range matches {
		absolute, err := filepath.Abs(match)
		if err != nil {
			return nil, fmt.Errorf("resolve input %q: %w", match, err)
		}
		info, err := os.Stat(absolute)
		if err != nil {
			return nil, fmt.Errorf("inspect input %q: %w", match, err)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("input %q is not a regular file", match)
		}
		matches[i] = absolute
	}
	return matches, nil
}

func globInputs(pattern string) ([]string, error) {
	if _, err := filepath.Match(pattern, ""); err != nil {
		return nil, err
	}

	separator := string(filepath.Separator)
	parts := strings.Split(pattern, separator)
	for i := 0; i < len(parts)-1; i++ {
		if parts[i] != "**" {
			continue
		}

		rootPattern := "."
		if i > 0 {
			rootPattern = strings.Join(parts[:i], separator)
			if filepath.IsAbs(pattern) && rootPattern == filepath.VolumeName(pattern) {
				rootPattern += separator
			}
		}
		roots, err := filepath.Glob(rootPattern)
		if err != nil {
			return nil, err
		}
		suffix := strings.Join(parts[i+1:], separator)
		seen := make(map[string]bool)
		var matches []string
		var visit func(string) error
		visit = func(dir string) error {
			found, err := globInputs(filepath.Join(escapeGlobPath(dir), suffix))
			if err != nil {
				return err
			}
			for _, match := range found {
				if !seen[match] {
					seen[match] = true
					matches = append(matches, match)
				}
			}
			entries, err := os.ReadDir(dir)
			if err != nil {
				return fmt.Errorf("read directory %q: %w", dir, err)
			}
			for _, entry := range entries {
				if entry.IsDir() {
					if err := visit(filepath.Join(dir, entry.Name())); err != nil {
						return err
					}
				}
			}
			return nil
		}
		for _, root := range roots {
			info, err := os.Stat(root)
			if err != nil {
				return nil, fmt.Errorf("inspect directory %q: %w", root, err)
			}
			if info.IsDir() {
				if err := visit(root); err != nil {
					return nil, err
				}
			}
		}
		sort.Strings(matches)
		return matches, nil
	}
	return filepath.Glob(pattern)
}

func escapeGlobPath(path string) string {
	var escaped strings.Builder
	for _, char := range path {
		switch char {
		case '*', '?', '[':
			escaped.WriteByte('[')
			escaped.WriteRune(char)
			escaped.WriteByte(']')
		case '\\':
			if filepath.Separator != '\\' {
				escaped.WriteByte('\\')
			}
			escaped.WriteRune(char)
		default:
			escaped.WriteRune(char)
		}
	}
	return escaped.String()
}

func planOutputs(inputs, formats []string, preserveExtension bool, output, size string, qualities []string) ([]string, error) {
	outdir, outfile := "", ""
	if output != "" {
		info, err := os.Stat(output)
		switch {
		case err == nil && info.IsDir():
			outdir = output
		case err != nil && !errors.Is(err, os.ErrNotExist):
			return nil, fmt.Errorf("inspect output %q: %w", output, err)
		case len(inputs) != 1 || os.IsPathSeparator(output[len(output)-1]):
			return nil, fmt.Errorf("output %q must be an existing directory for multiple inputs or directory paths", output)
		default:
			outfile = output
		}
	}

	inputInfos := make([]os.FileInfo, len(inputs))
	for i, input := range inputs {
		info, err := os.Stat(input)
		if err != nil {
			return nil, fmt.Errorf("inspect input %q: %w", input, err)
		}
		inputInfos[i] = info
	}

	outputs := make([]string, len(inputs))
	seen := make(map[string]bool)
	for i, input := range inputs {
		base := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))
		if size != "" {
			base += "_" + size
		}
		if qualities[i] != "" {
			base += "_q" + qualities[i]
		}
		extension := "." + formats[i]
		if preserveExtension {
			extension = filepath.Ext(input)
		}
		name := base + extension
		path := filepath.Join(filepath.Dir(input), name)
		if outdir != "" {
			path = filepath.Join(outdir, name)
		} else if outfile != "" {
			path = outfile
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, fmt.Errorf("resolve output %q: %w", path, err)
		}
		if seen[absolute] {
			return nil, fmt.Errorf("multiple inputs map to output %q", absolute)
		}
		seen[absolute] = true
		info, err := os.Stat(absolute)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("inspect output %q: %w", absolute, err)
		}
		if err == nil {
			if !info.Mode().IsRegular() {
				return nil, fmt.Errorf("output %q is not a regular file", absolute)
			}
			for j, inputInfo := range inputInfos {
				if os.SameFile(info, inputInfo) {
					return nil, fmt.Errorf("output %q would overwrite input %q", absolute, inputs[j])
				}
			}
		}
		outputs[i] = absolute
	}
	return outputs, nil
}

func convert(encoder, format, input, output, size, quality string, stderr io.Writer) error {
	temp, err := os.CreateTemp(filepath.Dir(output), ".qic-*."+format)
	if err != nil {
		return fmt.Errorf("prepare output %q: %w", output, err)
	}
	tempPath := temp.Name()
	defer os.Remove(tempPath)
	if err := temp.Close(); err != nil {
		return fmt.Errorf("prepare output %q: %w", output, err)
	}

	args := []string{input}
	if size != "" {
		args = append(args, "-resize", size+">")
	}
	if quality != "" {
		args = append(args, "-quality", quality)
	}
	switch format {
	case "webp":
		args = append(args, "-define", "webp:lossless=true", "-define", "webp:exact=true", "-define", "webp:method=6")
	case "jxl":
		args = append(args, "-define", "jxl:effort=9")
	case "png":
		args = append(args, "-define", "png:compression-level=9", "-define", "png:compression-filter=5")
	case "avif":
		args = append(args, "-depth", "10", "-define", "heic:bit-depth=10")
	}
	args = append(args, tempPath)
	cmd := exec.Command(encoder, args...)
	cmd.Stdout = stderr
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("convert %q to %q: %w", input, output, err)
	}
	if err := os.Rename(tempPath, output); err != nil {
		return fmt.Errorf("save output %q: %w", output, err)
	}
	return nil
}
