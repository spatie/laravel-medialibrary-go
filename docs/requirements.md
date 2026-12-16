---
title: Requirements
weight: 5
---

Media Library requires Go 1.27 and the official Laravel Go module `go.laravel.com v0.4.0`. Register a supported database driver and configure the disks used for originals and derivatives.

Storing and retrieving arbitrary files does not require an image binary. The default image processor uses `spatie/image-go` and requires ImageMagick 7's `magick` executable. Supported codecs depend on the ImageMagick build and its security policy.

Extra dependencies for non-image formats:

- PDF thumbnails require Ghostscript and an ImageMagick policy allowing PDF decoding.
- SVG thumbnails require an SVG-capable ImageMagick build.
- Video thumbnails require `ffmpeg`.
- WebP, AVIF, HEIC and TIFF depend on the codecs available in your ImageMagick build.

Image optimization uses `spatie/image-optimizer-go`. Install the optimizers for the formats you use, such as `jpegoptim`, `optipng`, `pngquant`, `gifsicle`, `svgo`, `cwebp` and `avifenc`. Missing optional optimizers follow that package's configured policy.

Run image conversion workers in a restricted environment. Limit upload sizes, image dimensions and external-process resources. Validate untrusted remote URLs against your own allowlist to prevent SSRF. ImageMagick's policy and the application's storage permissions are part of that boundary.
