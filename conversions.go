package medialibrary

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/storage"
)

// Conversion is resolved from its profile when a worker executes.
// Queued nil inherits Config.QueueConversions. False performs work before returning.
type Conversion struct {
	Name               string         `json:"name"`
	Collections        []string       `json:"collections"`
	Width              int            `json:"width"`
	Height             int            `json:"height"`
	Fit                string         `json:"fit"`
	Format             string         `json:"format"`
	Quality            int            `json:"quality"`
	Queued             *bool          `json:"queued"`
	NonOptimized       bool           `json:"non_optimized"`
	Responsive         bool           `json:"responsive"`
	PDFPage            int            `json:"pdf_page"`
	VideoSecond        float64        `json:"video_second"`
	KeepOriginalFormat bool           `json:"keep_original_format"`
	Manipulations      []Manipulation `json:"manipulations"`
}

// Manipulation is an ordered, persistable operation, never raw ImageMagick arguments.
// The default processor accepts the operations documented in the conversion API.
type Manipulation struct {
	Operation string    `json:"operation"`
	Arguments []float64 `json:"arguments"`
	Mode      string    `json:"mode"`
	Color     string    `json:"color"`
}

type ImageInfo struct{ Width, Height int }

// ImageProcessor is the image generator and manipulation boundary. Custom generators can handle other MIME types.
type ImageProcessor interface {
	Supports(Media) bool
	Convert(context.Context, []byte, Media, Conversion) ([]byte, ImageInfo, error)
}

func (c Conversion) applies(collection string) bool {
	return len(c.Collections) == 0 || slices.Contains(c.Collections, "*") || slices.Contains(c.Collections, collection)
}

// Regenerate schedules the selected conversions, or every conversion when names is empty.
func (l *Library) Regenerate(ctx context.Context, id int64, names []string, onlyMissing, queueAll bool) error {
	ctx = l.context(ctx)
	m, err := l.Find(ctx, id)
	if err != nil {
		return err
	}
	conversions := l.conversions(m)
	if len(conversions) == 0 {
		return nil
	}
	if l.config.Processor == nil {
		return fmt.Errorf("medialibrary: image processor is not configured")
	}
	if !l.config.Processor.Supports(m) {
		return nil
	}
	var immediate, queued []string
	seen := map[string]bool{}
	for _, c := range conversions {
		if !validName(c.Name) || seen[c.Name] {
			return fmt.Errorf("medialibrary: invalid or duplicate conversion %q", c.Name)
		}
		seen[c.Name] = true
		if !c.applies(m.CollectionName) || len(names) > 0 && !slices.Contains(names, c.Name) {
			continue
		}
		onQueue := l.config.QueueConversions
		if c.Queued != nil {
			onQueue = *c.Queued
		}
		if onQueue || queueAll {
			queued = append(queued, c.Name)
		} else {
			immediate = append(immediate, c.Name)
		}
	}
	if len(immediate) > 0 {
		if err := l.dispatch(ctx, id, immediate, onlyMissing, false, false); err != nil {
			return err
		}
	}
	if len(queued) > 0 {
		return l.dispatch(ctx, id, queued, onlyMissing, true, false)
	}
	return nil
}

// PerformConversions is the worker-facing entry point used by custom jobs too.
func (l *Library) PerformConversions(ctx context.Context, id int64, names []string, onlyMissing bool) error {
	ctx = l.context(ctx)
	m, err := l.Find(ctx, id)
	if err != nil {
		return err
	}
	if l.config.Processor == nil {
		return fmt.Errorf("medialibrary: image processor is not configured")
	}
	if !l.config.Processor.Supports(m) {
		return nil
	}
	original, err := storage.Use(m.Disk).GetWithLimit(ctx, m.OriginalPath, l.config.MaxFileSize)
	if err != nil {
		return err
	}
	for _, c := range l.conversions(m) {
		if !c.applies(m.CollectionName) || len(names) > 0 && !slices.Contains(names, c.Name) {
			continue
		}
		if !validName(c.Name) {
			return ErrConversion
		}
		if onlyMissing && m.HasGeneratedConversion(c.Name) {
			exists, err := storage.Use(m.ConversionsDisk).Exists(ctx, m.GeneratedConversions[c.Name])
			if err != nil {
				return err
			}
			if exists {
				continue
			}
		}
		extension := resultExtension(m, c)
		c.Format = strings.ToLower(extension)
		if c.Width < 0 || c.Height < 0 || c.Quality < 0 || c.Quality > 100 || !validName(c.Format) {
			return fmt.Errorf("medialibrary: invalid conversion %q", c.Name)
		}
		if err := event.Dispatch(ctx, ConversionStarting{m, c.Name}); err != nil {
			return err
		}
		c.Manipulations = slices.Concat(m.Manipulations["*"], m.Manipulations[c.Name], c.Manipulations)
		output, _, err := l.config.Processor.Convert(ctx, original, m, c)
		if err != nil {
			return err
		}
		filename := l.config.FileName(m.FileName, c.Name, extension)
		p, err := l.filePath(m, "conversions", filename)
		if err != nil {
			return err
		}
		if err := storage.Use(m.ConversionsDisk).WriteStream(ctx, p, bytes.NewReader(output)); err != nil {
			return err
		}
		m, err = l.Find(ctx, id)
		if err != nil {
			return err
		}
		if m.GeneratedConversions == nil {
			m.GeneratedConversions = map[string]string{}
		}
		m.GeneratedConversions[c.Name] = p
		if err := l.config.Store.Save(ctx, &m); err != nil {
			return err
		}
		if err := event.Dispatch(ctx, ConversionCompleted{m, c.Name}); err != nil {
			return err
		}
		if c.Responsive {
			if err := l.GenerateResponsive(ctx, id, c.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

// conversionPath is where PerformConversions stores the named conversion of m.
func (l *Library) conversionPath(m Media, name string) (string, error) {
	c := Conversion{Name: name}
	for _, candidate := range l.conversions(m) {
		if candidate.Name == name && candidate.applies(m.CollectionName) {
			c = candidate
			break
		}
	}
	return l.filePath(m, "conversions", l.config.FileName(m.FileName, name, resultExtension(m, c)))
}

// FileSizeOptimizedWidths predicts sizes in 30 percent steps, matching the PHP calculator.
func FileSizeOptimizedWidths(size int64, width, height int) []int {
	if width < 1 || height < 1 {
		return nil
	}
	widths := []int{width}
	predicted := float64(size)
	for size > 0 {
		predicted *= 0.7
		w := int(math.Floor(float64(width) * math.Sqrt(predicted/float64(size))))
		if predicted < 10*1024 || w < 20 {
			return widths
		}
		if w < widths[len(widths)-1] {
			widths = append(widths, w)
		}
	}
	return widths
}

// GenerateResponsive builds variants of the original or a named conversion using the configured width calculator.
func (l *Library) GenerateResponsive(ctx context.Context, id int64, conversion string) error {
	ctx = l.context(ctx)
	m, err := l.Find(ctx, id)
	if err != nil {
		return err
	}
	if l.config.Processor == nil {
		return fmt.Errorf("medialibrary: image processor is not configured")
	}
	if !l.config.Processor.Supports(m) {
		return nil
	}
	disk, p, err := l.Path(m, conversion)
	if err != nil {
		return err
	}
	data, err := storage.Use(disk).GetWithLimit(ctx, p, l.config.MaxFileSize)
	if err != nil {
		return err
	}
	c := Conversion{Name: "responsive", Format: "jpg", NonOptimized: true}
	source := m
	if conversion != "" {
		source.MIMEType = http.DetectContentType(data)
		source.FileName = "conversion.jpg"
	}
	_, info, err := l.config.Processor.Convert(ctx, data, source, c)
	if err != nil {
		return err
	}
	widths := l.config.Widths(int64(len(data)), info.Width, info.Height)
	extension := responsiveExtension(p)
	generatedFor := conversion
	if generatedFor == "" {
		generatedFor = "media_library_original"
	}
	variant := c
	variant.Format = strings.ToLower(extension)
	var images []ResponsiveImage
	for _, width := range widths {
		if width < 1 || width > info.Width {
			return fmt.Errorf("medialibrary: responsive width must be within the original image")
		}
		variant.Width = width
		output, dimensions, err := l.config.Processor.Convert(ctx, data, source, variant)
		if err != nil {
			return err
		}
		filename := l.config.ResponsiveFileName(m.FileName) + "___" + generatedFor + "_" + strconv.Itoa(dimensions.Width) + "_" + strconv.Itoa(dimensions.Height) + "." + extension
		p, err := l.filePath(m, "responsive-images", filename)
		if err != nil {
			return err
		}
		if err := storage.Use(m.ConversionsDisk).WriteStream(ctx, p, bytes.NewReader(output)); err != nil {
			return err
		}
		images = append(images, ResponsiveImage{p, dimensions.Width, dimensions.Height})
	}
	var placeholder string
	if l.config.Placeholder != nil {
		c.Width = min(32, info.Width)
		tiny, dimensions, err := l.config.Processor.Convert(ctx, data, source, c)
		if err != nil {
			return err
		}
		placeholder, err = l.config.Placeholder(ctx, tiny, dimensions)
		if err != nil {
			return err
		}
	}
	m, err = l.Find(ctx, id)
	if err != nil {
		return err
	}
	if m.ResponsiveImages == nil {
		m.ResponsiveImages = map[string][]ResponsiveImage{}
	}
	previous := m.ResponsiveImages[conversion]
	m.ResponsiveImages[conversion] = images
	if m.Placeholders == nil {
		m.Placeholders = map[string]string{}
	}
	delete(m.Placeholders, conversion)
	if placeholder != "" {
		m.Placeholders[conversion] = placeholder
	}
	if err := l.config.Store.Save(ctx, &m); err != nil {
		return err
	}
	if err := db.AfterCommit(ctx, func(ctx context.Context) error {
		var errs []error
		for _, old := range previous {
			if slices.ContainsFunc(images, func(image ResponsiveImage) bool { return image.Path == old.Path }) {
				continue
			}
			if err := storage.Use(m.ConversionsDisk).Delete(ctx, old.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	}); err != nil {
		return err
	}
	return event.Dispatch(ctx, ResponsiveImagesGenerated{m, conversion})
}

// responsiveExtension keeps the format of the image the variants are made from, as PHP does.
// Sources that are not JPEG, PNG, GIF, WebP or AVIF images produce JPEG variants.
func responsiveExtension(source string) string {
	extension := strings.TrimPrefix(pathExtension(path.Base(source)), ".")
	if slices.Contains([]string{"jpg", "jpeg", "pjpg", "png", "gif", "webp", "avif"}, strings.ToLower(extension)) {
		return extension
	}
	return "jpg"
}

// EmbeddedPlaceholder wraps a tiny JPEG in a blurred SVG data URI without additional files.
func EmbeddedPlaceholder(ctx context.Context, jpeg []byte, size ImageInfo) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	svg := fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d"><filter id="b"><feGaussianBlur stdDeviation="2"/></filter><image width="100%%" height="100%%" filter="url(#b)" href="data:image/jpeg;base64,%s"/></svg>`, size.Width, size.Height, base64.StdEncoding.EncodeToString(jpeg))
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(svg)), nil
}

var keptImageFormats = []string{"jpg", "jpeg", "pjpg", "png", "gif", "webp", "avif"}

// resultExtension matches PHP's Conversion::getResultExtension. Only image originals keep their format and the
// extension's case, so a kept PDF conversion is still a JPEG.
func resultExtension(m Media, c Conversion) string {
	extension := strings.TrimPrefix(pathExtension(m.FileName), ".")
	if c.KeepOriginalFormat && slices.Contains(keptImageFormats, strings.ToLower(extension)) {
		return extension
	}
	if c.Format != "" {
		return c.Format
	}
	return "jpg"
}

func pathExtension(name string) string {
	if at := strings.LastIndexByte(name, '.'); at >= 0 {
		return name[at:]
	}
	return ""
}

// RegenerateAll processes a bounded page at a time. It also works with custom stores and model tables.
func (l *Library) RegenerateAll(ctx context.Context, names []string, onlyMissing, queueAll bool) error {
	ctx = l.context(ctx)
	var after int64
	for {
		page, err := l.config.Store.Page(ctx, after, 100)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			return nil
		}
		for _, m := range page {
			if err := l.Regenerate(ctx, m.ID, names, onlyMissing, queueAll); err != nil {
				return err
			}
			after = m.ID
		}
	}
}
