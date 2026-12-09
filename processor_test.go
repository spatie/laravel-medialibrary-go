package medialibrary_test

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path"
	"strings"
	"testing"

	spatieimage "github.com/spatie/image-go"
	imageoptimizer "github.com/spatie/image-optimizer-go"
	ml "github.com/spatie/laravel-medialibrary-go"
	"go.laravel.com/db"
	"go.laravel.com/queue"
	"go.laravel.com/storage"
)

func raster(t *testing.T) []byte {
	t.Helper()
	pixels := image.NewNRGBA(image.Rect(0, 0, 120, 60))
	for y := range 60 {
		for x := range 120 {
			value := color.NRGBA{R: 255, A: 255}
			if x >= 60 {
				value = color.NRGBA{B: 255, A: 255}
			}
			pixels.SetNRGBA(x, y, value)
		}
	}
	var encoded bytes.Buffer
	noError(t, png.Encode(&encoded, pixels))
	return encoded.Bytes()
}

func requireMagick(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("magick"); err != nil {
		t.Fatal("ImageMagick 7 is required for image integration tests")
	}
}

func TestDefaultProcessorUsesReleasedImageOperations(t *testing.T) {
	requireMagick(t)
	p := ml.NewDefaultProcessor()
	p.Optimizer = nil
	m := ml.Media{FileName: "source.png", MIMEType: "image/png"}
	for _, tc := range []struct {
		name          string
		operations    []ml.Manipulation
		width, height int
		blue          bool
	}{
		{"manual-crop", []ml.Manipulation{{Operation: "manual-crop", Arguments: []float64{30, 20, 80, 10}}}, 30, 20, true},
		{"ordered", []ml.Manipulation{{Operation: "flip", Mode: "horizontal"}, {Operation: "crop", Mode: "West", Arguments: []float64{20, 40}}}, 20, 40, true},
		{"rotate", []ml.Manipulation{{Operation: "orientation", Arguments: []float64{90}}, {Operation: "manual-crop", Arguments: []float64{20, 20, 0, 80}}}, 20, 20, true},
		{"focal", []ml.Manipulation{{Operation: "focal-crop-and-resize", Arguments: []float64{20, 20, 100, 50}}}, 20, 20, true},
		{"resize", []ml.Manipulation{{Operation: "resize", Arguments: []float64{36, 18}}, {Operation: "crop", Mode: "East", Arguments: []float64{8, 18}}}, 8, 18, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data, info, err := p.Convert(t.Context(), raster(t), m, ml.Conversion{Format: "png", Manipulations: tc.operations})
			noError(t, err)
			if info.Width != tc.width || info.Height != tc.height {
				t.Fatalf("info %+v", info)
			}
			assertFrame(t, data, tc.width, tc.height, tc.blue)
		})
	}
	data, info, err := p.Convert(t.Context(), []byte(`<svg xmlns="http://www.w3.org/2000/svg" width="96" height="48"><rect width="96" height="48" fill="blue"/></svg>`), ml.Media{FileName: "vector.svg", MIMEType: "image/svg+xml"}, ml.Conversion{Width: 48, Format: "png"})
	noError(t, err)
	if info != (ml.ImageInfo{Width: 48, Height: 24}) {
		t.Fatalf("SVG size %+v", info)
	}
	assertFrame(t, data, 48, 24, true)
	p.Configure = func(_ context.Context, pixels *spatieimage.Image, _ ml.Media, _ ml.Conversion) error {
		return pixels.Resize(17, 9).Err()
	}
	data, info, err = p.Convert(t.Context(), raster(t), m, ml.Conversion{KeepOriginalFormat: true})
	noError(t, err)
	_, err = png.Decode(bytes.NewReader(data))
	noError(t, err)
	if info != (ml.ImageInfo{Width: 17, Height: 9}) {
		t.Fatalf("custom image callback not used: %+v", info)
	}
}

type imageOptimizerFunc func(context.Context, string) error

func (f imageOptimizerFunc) Optimize(ctx context.Context, filename string) error {
	return f(ctx, filename)
}

func TestDefaultProcessorOptimizationAndInvalidSpecifications(t *testing.T) {
	requireMagick(t)
	p := ml.NewDefaultProcessor()
	m := ml.Media{FileName: "source.png", MIMEType: "image/png"}
	failure := errors.New("optimizer unavailable")
	p.Optimizer = imageOptimizerFunc(func(context.Context, string) error { return failure })
	if _, _, err := p.Convert(t.Context(), raster(t), m, ml.Conversion{}); !errors.Is(err, failure) {
		t.Fatalf("optimizer failure lost: %v", err)
	}
	data, _, err := p.Convert(t.Context(), raster(t), m, ml.Conversion{NonOptimized: true})
	noError(t, err)
	_, err = jpeg.Decode(bytes.NewReader(data))
	noError(t, err)
	var staged string
	p.Optimizer = imageOptimizerFunc(func(ctx context.Context, filename string) error {
		staged = filename
		return os.WriteFile(filename, []byte("optimized result"), 0o600)
	})
	data, _, err = p.Convert(t.Context(), raster(t), m, ml.Conversion{})
	noError(t, err)
	if string(data) != "optimized result" {
		t.Fatalf("optimizer output was discarded: %q", data)
	}
	if _, err := os.Stat(staged); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("optimizer staging file leaked: %v", err)
	}
	for _, operation := range []ml.Manipulation{
		{Operation: "raw", Mode: "@secret"}, {Operation: "width"},
		{Operation: "width", Arguments: []float64{1.5}}, {Operation: "width", Arguments: []float64{math.Inf(1)}},
		{Operation: "width", Arguments: []float64{math.Exp2(63)}},
		{Operation: "gamma", Arguments: []float64{math.NaN()}},
		{Operation: "flip", Mode: "invalid"}, {Operation: "fit", Mode: "invalid", Arguments: []float64{20, 10}},
		{Operation: "border", Mode: "invalid", Arguments: []float64{1}},
	} {
		if _, _, err := p.Convert(t.Context(), raster(t), m, ml.Conversion{Manipulations: []ml.Manipulation{operation}}); err == nil {
			t.Fatalf("invalid manipulation accepted: %+v", operation)
		}
	}
	cancelled, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := p.Convert(cancelled, raster(t), m, ml.Conversion{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
	if _, err := exec.LookPath("jpegoptim"); err == nil {
		chain := imageoptimizer.NewChain(imageoptimizer.Jpegoptim.WithOptions("--strip-all"))
		chain.Throws = true
		p.Optimizer = chain
		data, _, err := p.Convert(t.Context(), raster(t), m, ml.Conversion{Width: 40})
		noError(t, err)
		pixels, err := jpeg.Decode(bytes.NewReader(data))
		noError(t, err)
		if pixels.Bounds().Dx() != 40 || pixels.Bounds().Dy() != 20 {
			t.Fatalf("optimized image size %v", pixels.Bounds())
		}
	}
}

func TestRealConversionsAndResponsiveImagesThroughDatabaseWorker(t *testing.T) {
	requireMagick(t)
	client := queuedApplication(t, "database", func(c *ml.Config) {
		c.Migrations = append(c.Migrations, db.Migration{Name: "queue_tables", Run: queue.CreateTables})
		c.Widths = func(int64, int, int) []int { return []int{40, 20} }
		c.Profiles["article"] = ml.StaticProfile{MediaConversions: []ml.Conversion{{Name: "thumb", Width: 40, Height: 20, Fit: "stretch", Format: "png", NonOptimized: true, Responsive: true,
			Manipulations: []ml.Manipulation{{Operation: "crop", Mode: "West", Arguments: []float64{30, 30}}},
		}}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	m, err := l.AddMediaFromStream(ml.Owner{Type: "article", ID: "image-worker"}, "source.png", bytes.NewReader(raster(t))).WithManipulations(map[string][]ml.Manipulation{
		"*": {{Operation: "flip", Mode: "horizontal"}},
	}).ToMediaCollection(ctx, "images")
	noError(t, err)
	if m.HasGeneratedConversion("thumb") {
		t.Fatal("conversion ran before worker")
	}
	client.Command("queue:work database --stop-when-empty").AssertSuccessful()
	client.AssertDatabaseCount("failed_jobs", 0)
	m, err = l.Find(ctx, m.ID)
	noError(t, err)
	data, err := storage.Use(m.ConversionsDisk).Get(ctx, m.GeneratedConversions["thumb"])
	noError(t, err)
	assertFrame(t, data, 40, 20, true)
	variants := m.ResponsiveImages["thumb"]
	if len(variants) != 2 || variants[0].Width != 40 || variants[1].Width != 20 || variants[1].Height != 10 || m.Placeholders["thumb"] == "" {
		t.Fatalf("responsive output %+v, placeholders %v", variants, m.Placeholders)
	}
	if !strings.HasSuffix(variants[1].Path, "/responsive-images/source___thumb_20_10.png") {
		t.Fatalf("responsive variant of a PNG conversion named %q", variants[1].Path)
	}
	for _, variant := range variants {
		data, err := storage.Use(m.ConversionsDisk).Get(ctx, variant.Path)
		noError(t, err)
		pixels, err := png.Decode(bytes.NewReader(data))
		noError(t, err)
		r, _, b, _ := pixels.At(0, 0).RGBA()
		if b < 60000 || r > 1000 {
			t.Fatalf("responsive variant used original pixels instead of converted pixels: %d %d", r, b)
		}
	}
	markup, err := l.ImageHTML(ctx, m, "thumb", map[string]string{"sizes": "50vw"})
	noError(t, err)
	token, err := xml.NewDecoder(strings.NewReader(markup)).Token()
	noError(t, err)
	imageTag, ok := token.(xml.StartElement)
	if !ok || imageTag.Name.Local != "img" {
		t.Fatalf("expected an image element: %s", markup)
	}
	attrs := map[string]string{}
	for _, attribute := range imageTag.Attr {
		attrs[attribute.Name.Local] = attribute.Value
	}
	wantSrcset, err := l.Srcset(ctx, m, "thumb")
	noError(t, err)
	if attrs["srcset"] != wantSrcset || attrs["sizes"] != "50vw" {
		t.Fatalf("responsive attributes changed during rendering: %v", attrs)
	}
	noError(t, storage.Use(m.ConversionsDisk).Delete(ctx, m.GeneratedConversions["thumb"]))
	noError(t, l.Regenerate(ctx, m.ID, []string{"thumb"}, true, false))
	client.Command("queue:work database --stop-when-empty").AssertSuccessful()
	if exists, err := storage.Use(m.ConversionsDisk).Exists(ctx, m.GeneratedConversions["thumb"]); err != nil || !exists {
		t.Fatalf("only-missing did not recreate deleted conversion: %v %v", exists, err)
	}
}

type variantProcessor struct{}

func (variantProcessor) Supports(ml.Media) bool { return true }
func (variantProcessor) Convert(_ context.Context, _ []byte, _ ml.Media, c ml.Conversion) ([]byte, ml.ImageInfo, error) {
	if c.Width == 0 {
		return nil, ml.ImageInfo{Width: 120, Height: 60}, nil
	}
	return []byte(c.Format), ml.ImageInfo{Width: c.Width, Height: c.Width / 2}, nil
}

func TestResponsiveVariantsUsePHPNamesAndSourceFormat(t *testing.T) {
	widths := []int{120, 60}
	client := application(t, func(c *ml.Config) {
		c.Processor = variantProcessor{}
		c.Placeholder = nil
		c.Widths = func(int64, int, int) []int { return widths }
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "responsive"}
	for _, tc := range []struct{ file, variant, format string }{
		{"Photo.PNG", "Photo___media_library_original_60_30.PNG", "png"},
		{"scan.pdf", "scan___media_library_original_60_30.jpg", "jpg"},
	} {
		widths = []int{120, 60}
		m, err := l.AddMediaFromString(owner, "input").UsingFileName(tc.file).WithResponsiveImages().ToMediaCollection(ctx, "files")
		noError(t, err)
		variants := m.ResponsiveImages[""]
		if len(variants) != 2 || path.Base(variants[1].Path) != tc.variant || variants[1].Width != 60 || variants[1].Height != 30 {
			t.Fatalf("%s: responsive variants %+v, want %s", tc.file, variants, tc.variant)
		}
		data, err := storage.Use(m.ConversionsDisk).Get(ctx, variants[1].Path)
		noError(t, err)
		if string(data) != tc.format {
			t.Fatalf("%s: variant encoded as %q, want %q", tc.file, data, tc.format)
		}
		widths = []int{60}
		noError(t, l.GenerateResponsive(ctx, m.ID, ""))
		if exists, err := storage.Use(m.ConversionsDisk).Exists(ctx, variants[0].Path); err != nil || exists {
			t.Fatalf("regeneration retained obsolete width: %v %v", exists, err)
		}
		data, err = storage.Use(m.ConversionsDisk).Get(ctx, variants[1].Path)
		noError(t, err)
		if string(data) != tc.format {
			t.Fatalf("regeneration removed a reused path: %q", data)
		}
	}
}
