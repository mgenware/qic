package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const usage = `Usage: qic [-to format] [-size geometry] [-scale factor] [-q quality] [-size-cap-q size_kb:quality] [-screen] [-no-suffix] [-destroy] <input> [output]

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
	destroy := flags.Bool("destroy", false, "delete each input after its conversion succeeds")
	noSuffix := flags.Bool("no-suffix", false, "omit option suffixes from generated output names")
	screen := flags.Bool("screen", false, "AVIF screenshot settings (10-bit 4:4:4, quality 75, speed 0)")
	size := flags.String("size", "", "maximum dimensions, resized without upscaling")
	scale := float64(0)
	flags.Func("scale", "resize image by a positive multiplier or ratio", func(value string) error {
		n, err := parseScale(value)
		if err != nil {
			return err
		}
		scale = n
		return nil
	})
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
	sizeCapBytes := int64(0)
	sizeCapQuality := ""
	flags.Func("size-cap-q", "retry oversized output with the specified AVIF/JPEG quality", func(value string) error {
		parts := strings.Split(value, ":")
		if len(parts) != 2 {
			return errors.New("size-cap-q must be in the form <size_kb>:<quality>, e.g. 300:62")
		}
		sizeKB, err := strconv.ParseInt(parts[0], 10, 64)
		if err != nil || sizeKB <= 0 || sizeKB > int64(^uint64(0)>>1)/1000 {
			return errors.New("size-cap-q size must be a positive number of kilobytes")
		}
		retryQuality, err := strconv.Atoi(parts[1])
		if err != nil || retryQuality < 0 || retryQuality > 100 {
			return errors.New("size-cap-q quality must be an integer between 0 and 100")
		}
		sizeCapBytes = sizeKB * 1000
		sizeCapQuality = strconv.Itoa(retryQuality)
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
	if *size != "" && scale > 0 {
		return errors.New("-size and -scale cannot be used together")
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
		if sizeCapQuality != "" && formats[i] != "avif" && formats[i] != "jpeg" {
			return errors.New("-size-cap-q is only supported for avif and jpeg")
		}
		if *screen && formats[i] != "avif" {
			return errors.New("-screen is only supported for avif")
		}
		switch formats[i] {
		case "avif":
			qualities[i] = quality
			if qualities[i] == "" {
				qualities[i] = "62"
				if *screen {
					qualities[i] = "75"
				}
			}
		case "jpeg":
			qualities[i] = quality
			if qualities[i] == "" {
				qualities[i] = "85"
			}
		}
	}
	outputs, err := planOutputs(inputs, formats, format == "", output, *size, scale, qualities, *noSuffix)
	if err != nil {
		return err
	}
	encoder, err := exec.LookPath("magick")
	if err != nil {
		return fmt.Errorf("magick is required for image conversion: %w", err)
	}
	screenEncoder := ""
	if *screen {
		screenEncoder, err = exec.LookPath("avifenc")
		if err != nil {
			return fmt.Errorf("avifenc is required for -screen AVIF conversion: %w", err)
		}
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
		convertInput := func(quality string) error {
			if *screen {
				return convertScreenAVIF(encoder, screenEncoder, input, outputs[i], *size, scale, quality, stderr)
			}
			return convert(encoder, formats[i], input, outputs[i], *size, scale, quality, stderr)
		}
		if err := convertInput(encoderQuality); err != nil {
			return err
		}
		outputInfo, err := os.Stat(outputs[i])
		if err != nil {
			return fmt.Errorf("inspect output %q: %w", outputs[i], err)
		}
		if sizeCapBytes > 0 && outputInfo.Size() > sizeCapBytes {
			if _, err := fmt.Fprintf(stderr, "qic: output %q exceeds %d KB; retrying with -q %s\n", outputs[i], sizeCapBytes/1000, sizeCapQuality); err != nil {
				return fmt.Errorf("report size-cap retry for %q: %w", input, err)
			}
			if err := convertInput(sizeCapQuality); err != nil {
				return err
			}
			outputInfo, err = os.Stat(outputs[i])
			if err != nil {
				return fmt.Errorf("inspect output %q after size-cap retry: %w", outputs[i], err)
			}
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
		if *destroy {
			if err := os.Remove(input); err != nil {
				return fmt.Errorf("delete input %q: %w", input, err)
			}
		}
	}
	return nil
}

func parseScale(value string) (float64, error) {
	var scale float64
	if strings.Contains(value, "/") {
		parts := strings.Split(value, "/")
		if len(parts) != 2 {
			return 0, errors.New("scale must be a positive number or ratio, e.g. 0.333 or 1/3")
		}
		numerator, numeratorErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		denominator, denominatorErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if numeratorErr != nil || denominatorErr != nil || numerator <= 0 || denominator <= 0 {
			return 0, errors.New("scale must be a positive number or ratio, e.g. 0.333 or 1/3")
		}
		scale = numerator / denominator
	} else {
		n, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return 0, errors.New("scale must be a positive number or ratio, e.g. 0.333 or 1/3")
		}
		scale = n
	}
	if scale <= 0 || math.IsNaN(scale) || math.IsInf(scale, 0) {
		return 0, errors.New("scale must be a positive number or ratio, e.g. 0.333 or 1/3")
	}
	return scale, nil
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

func planOutputs(inputs, formats []string, preserveExtension bool, output, size string, scale float64, qualities []string, noSuffix bool) ([]string, error) {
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
		if !noSuffix {
			if size != "" {
				base += "_" + size
			}
			if scale > 0 {
				base += "_x" + strconv.FormatFloat(scale, 'f', 1, 64)
			}
			if qualities[i] != "" {
				base += "_q" + qualities[i]
			}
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

func convert(encoder, format, input, output, size string, scale float64, quality string, stderr io.Writer) error {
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
	if scale > 0 {
		args = append(args, "-resize", scalePercentage(scale))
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
		args = append(args, "-depth", "10", "-define", "heic:bit-depth=10", "-define", "heic:speed=2")
	case "jpeg":
		args = append(args, "-define", "jpeg:optimize-coding=true")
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

func scalePercentage(scale float64) string {
	percentage := strconv.FormatFloat(scale*100, 'f', 6, 64)
	percentage = strings.TrimRight(strings.TrimRight(percentage, "0"), ".")
	if percentage == "0" {
		percentage = strconv.FormatFloat(scale*100, 'f', -1, 64)
	}
	return percentage + "%"
}

func convertScreenAVIF(magick, avifenc, input, output, size string, scale float64, quality string, stderr io.Writer) error {
	pngTemp, err := os.CreateTemp(filepath.Dir(output), ".qic-*.png")
	if err != nil {
		return fmt.Errorf("prepare screenshot input %q: %w", input, err)
	}
	pngPath := pngTemp.Name()
	defer os.Remove(pngPath)
	if err := pngTemp.Close(); err != nil {
		return fmt.Errorf("prepare screenshot input %q: %w", input, err)
	}

	avifTemp, err := os.CreateTemp(filepath.Dir(output), ".qic-*.avif")
	if err != nil {
		return fmt.Errorf("prepare output %q: %w", output, err)
	}
	avifPath := avifTemp.Name()
	defer os.Remove(avifPath)
	if err := avifTemp.Close(); err != nil {
		return fmt.Errorf("prepare output %q: %w", output, err)
	}
	if err := os.Remove(avifPath); err != nil {
		return fmt.Errorf("prepare output %q: %w", output, err)
	}

	magickArgs := []string{input}
	if size != "" {
		magickArgs = append(magickArgs, "-resize", size+">")
	}
	if scale > 0 {
		magickArgs = append(magickArgs, "-resize", scalePercentage(scale))
	}
	magickArgs = append(magickArgs, pngPath)
	magickCmd := exec.Command(magick, magickArgs...)
	magickCmd.Stdout = stderr
	magickCmd.Stderr = stderr
	if err := magickCmd.Run(); err != nil {
		return fmt.Errorf("prepare screenshot image %q: %w", input, err)
	}

	encode := func(tune string) ([]byte, error) {
		args := []string{"-y", "444", "-d", "10", "-q", quality, "-s", "0", "-a", "tune=" + tune, pngPath, avifPath}
		output, err := exec.Command(avifenc, args...).CombinedOutput()
		if len(output) > 0 {
			if _, writeErr := stderr.Write(output); writeErr != nil {
				return output, fmt.Errorf("report AVIF encoder output: %w", writeErr)
			}
		}
		return output, err
	}

	encoderOutput, err := encode("iq")
	if err != nil || unsupportedTuneIQ(encoderOutput) {
		if !unsupportedTuneIQ(encoderOutput) {
			return fmt.Errorf("convert screenshot %q to %q: %w", input, output, err)
		}
		if err := os.Remove(avifPath); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("prepare output %q for fallback: %w", output, err)
		}
		if _, writeErr := fmt.Fprintln(stderr, "qic: avifenc rejected tune=iq; retrying with tune=ssim"); writeErr != nil {
			return fmt.Errorf("report AVIF encoder fallback: %w", writeErr)
		}
		if _, err := encode("ssim"); err != nil {
			return fmt.Errorf("convert screenshot %q to %q with tune=ssim: %w", input, output, err)
		}
	}
	if err := os.Rename(avifPath, output); err != nil {
		return fmt.Errorf("save output %q: %w", output, err)
	}
	return nil
}

func unsupportedTuneIQ(output []byte) bool {
	message := strings.ToLower(string(output))
	return strings.Contains(message, "unsupported encoder parameter") ||
		(strings.Contains(message, "tune=iq") &&
			(strings.Contains(message, "unsupported") || strings.Contains(message, "not used")))
}
