---
title: Getting started with responsive images
weight: 1
---

Websites are viewed on all kinds of screens and connections. Sending the same huge image everywhere wastes bandwidth on mobile devices, while sending a tiny image looks blurry on desktop.

Media Library can generate image variations and HTML markup for responsive images automatically.

### Introducing the `srcset` attribute

Normally an image has a single `src` attribute. Adding `srcset` lets you list several versions alongside their widths, so the browser can choose a suitable file.

### A pragmatic `sizes` approach

Pair `srcset` with `sizes` to tell the browser how wide the image will appear at each breakpoint. For example, `"(max-width: 600px) 100vw, 600px"` describes an image that fills small screens and is 600 pixels wide on larger screens.

Unlike PHP's renderer, Go does not inject JavaScript to measure the element. Pass a `sizes` attribute matching your layout. Without one, the browser assumes `100vw`.

### Progressive image loading

When generating responsive images, Media Library creates a tiny blurred placeholder and embeds it as an SVG data URI in `srcset` with a `32w` descriptor, matching PHP. Set `Config.Placeholder` to nil to disable it. Your own component can use the placeholder for progressive loading.

### Generating the necessary images

Call `WithResponsiveImages` when adding an image:

```go
func addResponsiveImage(ctx context.Context, article *Article, pathToImage string) (medialibrary.Media, error) {
    return medialibrary.AddMedia(ctx, article, pathToImage).
        WithResponsiveImages().ToMediaCollection(ctx, "images")
}
```

Behind the scenes, Media Library queues a job to generate several widths. See [using your own width calculator](using-your-own-width-calculator.md) to customize them. Set `Collection.Responsive = true` to enable this for every upload in a collection.

### Displaying responsive images

Use `ImageHTML` to render an image with its `srcset`:

```go
func responsiveHTML(ctx context.Context, media medialibrary.Media) (string, error) {
    return medialibrary.From(ctx).ImageHTML(ctx, media, "", map[string]string{
        "alt": "A mountain reflected in a lake",
        "sizes": "(max-width: 600px) 100vw, 600px",
        "loading": "lazy",
    })
}
```

Reload the media after its worker completes. Use `Srcset` if you render your own template.

### Generating responsive images for conversions

Set `Conversion.Responsive = true` to generate responsive variants for a conversion. Pass its name to `ImageHTML` to render that conversion and its `srcset`.

### Regenerating and renaming

`GenerateResponsive(ctx, media.ID, "")` regenerates variants of the original. Pass a conversion name to regenerate its variants. After saving the new set, the library removes previously tracked variants that are no longer used. It keeps paths reused by the new set and leaves unrelated files alone.

Use `Rename` to change a media filename. It moves responsive images of both the original and its conversions and updates their stored paths, including when using `PHPStore`. Reload the media before rendering its new URLs.
