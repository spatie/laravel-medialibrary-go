# Associate files and image conversions with Laravel Go models

[![Latest version](https://img.shields.io/github/v/release/spatie/laravel-medialibrary-go?style=flat-square)](https://github.com/spatie/laravel-medialibrary-go/releases)
[![Tests](https://img.shields.io/github/actions/workflow/status/spatie/laravel-medialibrary-go/ci.yml?branch=main&style=flat-square)](https://github.com/spatie/laravel-medialibrary-go/actions/workflows/ci.yml)
[![Go Reference](https://pkg.go.dev/badge/github.com/spatie/laravel-medialibrary-go.svg)](https://pkg.go.dev/github.com/spatie/laravel-medialibrary-go)

This package can associate all sorts of files with Laravel Go models. It provides a simple API to work with them. Store files on any configured disk and generate thumbnails and responsive images.

This is the Go version of [spatie/laravel-medialibrary](https://github.com/spatie/laravel-medialibrary). Media Library Pro components are not included.

## Support us

[<img src="https://spatie.be/github-ad-image/laravel-medialibrary-go.jpg" alt="Support Spatie's open source work" width="419px" />](https://spatie.be/github-ad-click/laravel-medialibrary-go)

We invest a lot of resources into creating [best in class open source packages](https://spatie.be/open-source). You can support us by [buying one of our paid products](https://spatie.be/open-source/support-us).

We highly appreciate you sending us a postcard from your hometown, mentioning which of our package(s) you are using. You'll find our address on [our contact page](https://spatie.be/about-us). We publish all received postcards on [our virtual postcard wall](https://spatie.be/open-source/postcards).

## Installation

Requires Go 1.27 and `go.laravel.com v0.1.0`:

```sh
go get github.com/spatie/laravel-medialibrary-go@v0.1.2
```

Install the package explicitly in `bootstrap/app.go`:

```go
import (
    "github.com/spatie/laravel-medialibrary-go"
    laravel "go.laravel.com"
)

func Options() laravel.Options {
    return laravel.Options{
        Packages: []laravel.Package{ medialibrary.New() },
    }
}
```

Run your application's `laravel migrate` command to create the media table. Conversions require ImageMagick 7. See [requirements](docs/requirements.md) for PDF, SVG, video and optimization dependencies.

## Usage

Declare a native relationship on your model:

```go
type Article struct {
    ID int64
    Media []medialibrary.Media `model:"morph_many,name=owner"`
}
```

Attach a file to a saved article:

```go
func attachPhoto(r *web.Request, article *Article) *web.Response {
    media, err := medialibrary.AddMedia(r, article, "/path/to/photo.jpg").
        PreservingOriginal().
        ToMediaCollection(r, "images")
    if err != nil {
        return web.Fail(err)
    }
    url, err := medialibrary.From(r).URL(r, media, "")
    if err != nil {
        return web.Fail(err)
    }
    return web.JSON(map[string]string{"url": url})
}
```

`r` is the handler's `*web.Request`. Jobs and commands pass their `context.Context`. The model must already be saved.

Load attachments with `model.Load(ctx, &article, "media")` or eager load with `model.Query[Article]().With("media")`.

`ImageHTML` renders the native `media-library::image` view. Override it at `resources/views/vendor/media-library/image.html`. See the [upgrade guide](docs/upgrading.md) for the v0.1.1 model and schema changes.

For responsive images on a private disk, use `TemporarySrcset` to sign every responsive image URL, or `ResponsiveImageTemporaryURLs` if you only need the signed URLs:

```go
srcset, err := medialibrary.From(ctx).TemporarySrcset(ctx, media, "", 30*time.Minute, nil)
```

Pass a conversion name instead of `""` for its responsive images, and `0` for the configured default lifetime. These methods and `Config.ResponsiveImageTemporaryURL` are on `main` and have not been released yet. They are not included in v0.1.3. Signing options require a custom responsive-image signer because Laravel Go's disk API does not accept them. See [responsive images on a private disk](docs/responsive-images/getting-started-with-responsive-images.md#responsive-images-on-a-private-disk). Existing public URLs and automatic image rendering do not change.

Register conversions and collections when installing the package:

```go
func mediaPackage() *medialibrary.Package {
    return medialibrary.New(func(cfg *medialibrary.Config) {
        cfg.Profiles["article"] = medialibrary.StaticProfile{
            MediaCollections: []medialibrary.Collection{
                {Name: "images", AcceptsMIMETypes: []string{"image/jpeg", "image/png"}},
            },
            MediaConversions: []medialibrary.Conversion{
                {Name: "thumb", Width: 368, Height: 232, Fit: "crop"},
            },
        }
    })
}
```

Conversions are queued by default. Configure Laravel's queue and run a worker, or set `cfg.QueueConversions = false` for synchronous processing.

On `main`, `CopyWithConversions` copies already-generated conversions and eligible responsive images instead of processing them again. This feature has not been released yet. Conversions match by name and output format, so both models must use equivalent definitions. Missing or uncopyable conversions fall back to generation. See [copying media together with its conversions](docs/advanced-usage/moving-media.md#copying-media-together-with-its-conversions) for disk rules, S3 behavior and differences from PHP.

Read the [documentation](https://spatie.be/docs/laravel-medialibrary-go/v1/introduction) for more examples.

## Testing

```sh
go vet ./...
staticcheck ./...
go test -race ./...
```

## Changelog

Please see [CHANGELOG](CHANGELOG.md) for more information on what has changed recently.

## Contributing

Please see [CONTRIBUTING](CONTRIBUTING.md) for details. Coding agents should read [AGENTS.md](AGENTS.md) and load the relevant skills in `.agents/skills/`.

## Security Vulnerabilities

Please review [our security policy](SECURITY.md) on how to report security vulnerabilities.

## Credits

- [Freek Van der Herten](https://github.com/freekmurze)
- [All Contributors](https://github.com/spatie/laravel-medialibrary-go/graphs/contributors)

## License

The MIT License (MIT). Please see [License File](LICENSE.md) for more information.
