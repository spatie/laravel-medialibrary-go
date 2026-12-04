---
title: Defining conversions
weight: 2
---

Return `[]Conversion` from a profile or collection callback. See [defining conversions](../converting-images/defining-conversions.md) for examples.

## General fields

### `Name`

Give each conversion a unique path-safe name.

### `Collections`

Limits the conversion to one or more named collections. Leave it empty to use every collection.

### `Queued`

Set a pointer to `true` to run the conversion on the queue, or `false` to run it synchronously. Nil inherits `Config.QueueConversions`. Deferred conversions after the HTTP response are not supported.

### `KeepOriginalFormat`

Keeps the source image's format and extension, including its case, when the original is a JPG, JPEG, PJPG, PNG, GIF, WebP or AVIF file. This takes precedence over `Format` for those images. Other originals, such as PDFs and videos, use `Format`, or JPEG when it is empty.

### `NonOptimized`

Skips running image optimizers on the converted file.

### `Responsive`

Generates responsive image variations for this conversion. To use a custom width calculator, set `Config.Widths` for the library.

### `PDFPage`

Chooses which page of a PDF to render when generating a thumbnail. Page numbers start at 1, which is the default.

### `VideoSecond`

Chooses the timestamp in seconds to capture when generating a video thumbnail.

## Image manipulations

Set `Width` and `Height` to select output bounds. A single dimension preserves the aspect ratio unless you set `Fit`. The fit policies are `contain`, `max`, `crop`, `stretch`, `fill` and `fill-max`. With a fit policy, zero retains the corresponding original dimension.

Set `Quality` to an encoder quality from 0 to 100. Zero uses the default processor's quality.

Use `Manipulations` for ordered operations applied before the conversion's final dimensions.

`Manipulation` contains an `Operation`, numeric `Arguments`, an optional `Mode`, and an optional `Color`. It never accepts raw shell commands or ImageMagick argument lists.

Supported operations and argument order are:

- `width`, `height`, `quality`, `orientation`, `brightness`, `contrast`, `gamma`, `blur`, `sharpen` and `pixelate` take one value.
- `resize`, `fit` and `crop` take width and height. `fit` uses `Mode` for the fit policy, and `crop` uses it for Image's position.
- `manual-crop` and `focal-crop` take width, height, x and y.
- `focal-crop-and-resize` takes width, height and focal percentages x and y.
- `greyscale` and `sepia` take no arguments.
- `colorize` takes red, green and blue adjustments.
- `flip` takes no numeric arguments and uses `Mode` of `horizontal`, `vertical` or `both`.
- `border` takes width, uses `Mode` of `expand`, `overlay` or `shrink`, and uses `Color` for the border.

For `crop`, `Mode` uses position names such as `"Center"`, `"West"` and `"NorthEast"`. Invalid operations or arguments return an error.

## Customizing image processing

`NewDefaultProcessor()` creates the standard generators and default Image Optimizer chain. Replace its `Generators`, `Options`, `Optimizer` or `Configure` fields before registering the package:

```go
func configureProcessor(cfg *medialibrary.Config) {
    processor := medialibrary.NewDefaultProcessor()
    processor.Options = []image.Option{image.WithDriver(image.MagickDriver{Binary: "/opt/image/bin/magick"})}
    processor.Configure = func(ctx context.Context, pixels *image.Image, media medialibrary.Media, conversion medialibrary.Conversion) error {
        if conversion.Name == "thumb" {
            pixels.Greyscale()
        }
        return pixels.Err()
    }
    cfg.Processor = processor
}
```

Here `image` imports `github.com/spatie/image-go`. The callback runs after the conversion's manipulations and before encoding, giving you access to Image's full API.

Set `Optimizer` to nil to disable optimization. Replace `Config.Processor` entirely to use another image engine.

## Replacing jobs

Set `Config.ConversionJob` or `Config.ResponsiveJob` to replace a conversion job. Each `JobFactory` contains your job's `Prototype` and a `Make func(JobPayload) any` that returns a job of that type.

`JobPayload` carries `MediaID`, conversion `Names`, `OnlyMissing` and database `Connection`. A replacement's `Handle` should select `medialibrary.From(ctx).OnConnection(payload.Connection)` and call `PerformConversions` or `GenerateResponsive`. The framework serializes your actual replacement type and invokes it in the worker.

Your replacement can define native Laravel job options and middleware.
