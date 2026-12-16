---
title: Generating custom URLs
weight: 9
---

Whenever you call `URL`, Media Library delegates URL generation to the selected Laravel storage disk. To use a custom controller or CDN domain, replace `Config.URL`:

```go
func configureURLs(cfg *medialibrary.Config) {
    cfg.URL = func(ctx context.Context, media medialibrary.Media, conversion string) (string, error) {
        return "/media/" + media.UUID + "?conversion=" + url.QueryEscape(conversion), nil
    }
}
```

The callback returns the complete URL, including any version query string you want. `TemporaryURL` still uses the disk's temporary-URL support.

## Signing responsive image URLs

`Config.ResponsiveImageTemporaryURL`, `ResponsiveImageTemporaryURLs` and `TemporarySrcset` are available on `main` and have not been released yet. They are not included in v0.1.3.

To sign responsive image URLs through a custom controller or CDN, set `Config.ResponsiveImageTemporaryURL`. The callback receives the media, conversion name, responsive image with its stored disk-relative path, resolved lifetime and signing options. It returns the complete signed URL:

```go
func configureResponsiveURLs(cfg *medialibrary.Config) {
    cfg.ResponsiveImageTemporaryURL = func(ctx context.Context, media medialibrary.Media, conversion string, image medialibrary.ResponsiveImage, lifetime time.Duration, options map[string]string) (string, error) {
        query := url.Values{}
        for key, value := range options {
            query.Set(key, value)
        }
        target := &url.URL{Path: "/private-media/" + image.Path}
        return urls.TemporarySignedURL(ctx, target.EscapedPath(), lifetime, query)
    }
}
```

This example uses `net/url` and `go.laravel.com/urls`. Your application must register the `/private-media/` route, validate its signature, and serve the matching file from the correct disk. Authorize access before issuing a signed URL.

Both responsive-image methods always use this callback when it is supplied, whether or not you also set `Config.URL`. A callback error is returned to the caller without falling back to the disk.

Without a callback, the library signs each stored path through `Media.ConversionsDisk`, falling back to `Media.Disk` when it is empty. Unlike PHP, Laravel Go's disk signing API does not accept options. Pass `nil` or an empty map for the disk fallback. Nonempty options return an error matching `errors.ErrUnsupported` and require a custom signer.

`URL`, `Srcset` and automatic `ImageHTML` rendering continue to use their existing public URLs. See [responsive images on a private disk](../responsive-images/getting-started-with-responsive-images.md#responsive-images-on-a-private-disk) for usage examples.
