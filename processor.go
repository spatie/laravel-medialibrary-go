package medialibrary

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	image "github.com/spatie/image-go"
	imageoptimizer "github.com/spatie/image-optimizer-go"
	temporarydirectory "github.com/spatie/temporary-directory-go"
)

// DefaultProcessor translates persisted conversion specifications to Image Go operations.
// Configure it at startup. Its strategies must be safe for concurrent use.
type DefaultProcessor struct {
	Generators []Generator
	Options    []image.Option
	Optimizer  image.Optimizer
	Configure  func(context.Context, *image.Image, Media, Conversion) error
}

func NewDefaultProcessor() *DefaultProcessor {
	return &DefaultProcessor{Generators: DefaultGenerators(), Optimizer: imageoptimizer.New()}
}

func (p *DefaultProcessor) generator(m Media) Generator {
	generators := p.Generators
	if generators == nil {
		generators = DefaultGenerators()
	}
	for _, g := range generators {
		if g.Supports(m) {
			return g
		}
	}
	return nil
}

func (p *DefaultProcessor) Supports(m Media) bool { return p.generator(m) != nil }

func (p *DefaultProcessor) Convert(ctx context.Context, data []byte, m Media, c Conversion) (output []byte, info ImageInfo, err error) {
	g := p.generator(m)
	if g == nil {
		return nil, info, fmt.Errorf("medialibrary: no image generator for %q", m.MIMEType)
	}
	if c.Width < 0 || c.Height < 0 || c.Quality < 0 || c.Quality > 100 {
		return nil, info, fmt.Errorf("medialibrary: invalid conversion dimensions or quality")
	}
	data, err = g.Generate(ctx, data, m, c)
	if err != nil {
		return nil, info, err
	}
	pixels, err := image.FromBytes(ctx, data, p.Options...)
	if err != nil {
		return nil, info, err
	}
	for _, operation := range c.Manipulations {
		if err := applyManipulation(pixels, operation); err != nil {
			return nil, info, err
		}
	}
	if c.Fit != "" {
		pixels.Fit(image.Fit(c.Fit), c.Width, c.Height)
	} else if c.Width > 0 && c.Height > 0 {
		pixels.Fit(image.Contain, c.Width, c.Height)
	} else if c.Width > 0 {
		pixels.Width(c.Width)
	} else if c.Height > 0 {
		pixels.Height(c.Height)
	}
	if c.Quality != 0 {
		pixels.Quality(c.Quality)
	}
	if p.Configure != nil {
		if err := p.Configure(ctx, pixels, m, c); err != nil {
			return nil, info, err
		}
	}
	size, err := pixels.Size()
	if err != nil {
		return nil, info, err
	}
	info = ImageInfo{Width: size.Width, Height: size.Height}
	format := strings.ToLower(strings.TrimPrefix(resultExtension(m, c), "."))
	if pixels.Format(format).Err() != nil {
		return nil, info, pixels.Err()
	}
	if c.NonOptimized || p.Optimizer == nil {
		output, err = pixels.Encode(format)
		return output, info, err
	}
	dir, err := temporarydirectory.New()
	if err != nil {
		return nil, info, err
	}
	defer func() { err = errors.Join(err, dir.Close()) }()
	filename := filepath.Join(dir.Path(), "conversion."+format)
	if err := pixels.OptimizeWith(p.Optimizer).Save(filename); err != nil {
		return nil, info, err
	}
	output, err = os.ReadFile(filename)
	return output, info, err
}

func applyManipulation(pixels *image.Image, m Manipulation) error {
	count := 0
	switch m.Operation {
	case "width", "height", "quality", "orientation", "brightness", "contrast", "gamma", "blur", "sharpen", "pixelate", "border":
		count = 1
	case "resize", "fit", "crop":
		count = 2
	case "colorize":
		count = 3
	case "manual-crop", "focal-crop", "focal-crop-and-resize":
		count = 4
	case "greyscale", "sepia", "flip":
	default:
		return fmt.Errorf("medialibrary: unknown manipulation %q", m.Operation)
	}
	if len(m.Arguments) != count {
		return fmt.Errorf("medialibrary: %s expects %d arguments", m.Operation, count)
	}
	for index, value := range m.Arguments {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			return fmt.Errorf("medialibrary: %s arguments must be finite", m.Operation)
		}
		integer := m.Operation != "contrast" && m.Operation != "gamma" && m.Operation != "sharpen" && !(m.Operation == "focal-crop-and-resize" && index > 1)
		if integer && (value != math.Trunc(value) || value < float64(math.MinInt) || value >= float64(math.MaxInt)) {
			return fmt.Errorf("medialibrary: %s requires representable integer arguments", m.Operation)
		}
	}
	a := m.Arguments
	switch m.Operation {
	case "width":
		pixels.Width(int(a[0]))
	case "height":
		pixels.Height(int(a[0]))
	case "quality":
		pixels.Quality(int(a[0]))
	case "orientation":
		pixels.Orientation(int(a[0]))
	case "brightness":
		pixels.Brightness(int(a[0]))
	case "contrast":
		pixels.Contrast(a[0])
	case "gamma":
		pixels.Gamma(a[0])
	case "blur":
		pixels.Blur(int(a[0]))
	case "sharpen":
		pixels.Sharpen(a[0])
	case "pixelate":
		pixels.Pixelate(int(a[0]))
	case "resize":
		pixels.Resize(int(a[0]), int(a[1]))
	case "fit":
		mode := image.Contain
		if m.Mode != "" {
			mode = image.Fit(m.Mode)
		}
		pixels.Fit(mode, int(a[0]), int(a[1]))
	case "crop":
		position := image.Center
		if m.Mode != "" {
			position = image.Position(m.Mode)
		}
		pixels.Crop(int(a[0]), int(a[1]), position)
	case "manual-crop":
		pixels.ManualCrop(int(a[0]), int(a[1]), int(a[2]), int(a[3]))
	case "focal-crop":
		pixels.FocalCrop(int(a[0]), int(a[1]), int(a[2]), int(a[3]))
	case "focal-crop-and-resize":
		pixels.FocalCropAndResize(int(a[0]), int(a[1]), a[2], a[3])
	case "greyscale":
		pixels.Greyscale()
	case "sepia":
		pixels.Sepia()
	case "colorize":
		pixels.Colorize(int(a[0]), int(a[1]), int(a[2]))
	case "flip":
		direction, ok := map[string]image.FlipDirection{"": image.Horizontal, "horizontal": image.Horizontal, "vertical": image.Vertical, "both": image.Both}[m.Mode]
		if !ok {
			return fmt.Errorf("medialibrary: invalid flip direction %q", m.Mode)
		}
		pixels.Flip(direction)
	case "border":
		mode, ok := map[string]image.BorderType{"": image.BorderExpand, "expand": image.BorderExpand, "overlay": image.BorderOverlay, "shrink": image.BorderShrink}[m.Mode]
		if !ok {
			return fmt.Errorf("medialibrary: invalid border mode %q", m.Mode)
		}
		pixels.Border(int(a[0]), mode, m.Color)
	}
	return pixels.Err()
}
