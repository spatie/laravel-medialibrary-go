---
title: Base installation
weight: 4
---

## Upgrading to v0.1.6

Upgrade Laravel Go to v0.7.0 with this package. Apply the [v0.6 and v0.7 migration steps](https://github.com/laravel/go-framework/blob/v0.7.0/docs/upgrade.md) in order. Check inferred table and resource parameter names, custom commands and jobs, and decimal comparisons before deploying. The built-in media model explicitly uses the `media` table, so the new inflection rules do not rename it. No Media Library database migration is required.

Media Library can be installed as a Go module:

```sh
go get github.com/spatie/laravel-medialibrary-go@v0.1.6
```

Add the package to your application's `bootstrap/app.go`. Downloading the module alone does not activate it:

```go
import (
    "github.com/spatie/laravel-medialibrary-go"
    laravel "go.laravel.com"
)

func Options() laravel.Options {
    return laravel.Options{
        Packages: []laravel.Package{medialibrary.New()},
    }
}
```

## Preparing the database

Register your application's database driver, configure `DATABASE_URL` and run:

```sh
laravel migrate
```

The package registers its `media` table migrations, including the v0.1.1 migration from JSON snapshots to native model columns. Laravel Go migrations are forward-only. If you use a [custom media model](advanced-usage/using-your-own-model.md), replace `Config.Store` and `Config.Migrations` together. Back up existing databases before upgrading.

### Sharing a PHP media table

To share an existing spatie/laravel-medialibrary table with PHP, select `PHPStore` and disable the Go table migrations before registering the package:

```go
medialibrary.New(func(cfg *medialibrary.Config) {
    cfg.Store = medialibrary.NewPHPStore("media")
    cfg.Migrations = nil
})
```

PHP keeps owning the schema. Do not run the Go media table migrations against it. Match both applications' disks, paths, morph names and conversion definitions. Load shared media through the library methods rather than the owner's native `morph_many` relationship. See [coming from PHP](upgrading.md#coming-from-php) for the full setup and limitations.

## Configuring the package

There is no config publishing command in Go. Pass configuration callbacks to `New`. They run after environment defaults:

```go
func mediaPackage() *medialibrary.Package {
    return medialibrary.New(func(cfg *medialibrary.Config) {
        cfg.Disk = "public"
        cfg.MaxFileSize = 20 << 20
        cfg.QueueConversions = false
    })
}
```

`DefaultConfig()` exposes all defaults. The default disk is `public`, the maximum upload size is 10 MiB, and conversions are queued. Conversion files use the original disk unless another disk is selected.

Environment settings are `MEDIA_DISK`, `MEDIA_CONVERSIONS_DISK`, `MEDIA_MAX_FILE_SIZE` in bytes, `MEDIA_QUEUE_CONNECTION`, `MEDIA_QUEUE`, `QUEUE_CONVERSIONS_BY_DEFAULT`, `MEDIA_VERSION_URLS` and `MEDIA_PREFIX`. Invalid typed values stop startup.

## Adding a media disk

Configure every named disk in Laravel's filesystem settings. Public local disks need a mount. Serve private files through an authorized download route or a supported temporary URL.

## Setting up a queue

For database queues, register a migration calling `queue.CreateTables(ctx)`. Select your Laravel queue connection and run `laravel queue:work`. Package jobs are registered automatically.

## Setting up optimization tools

Install the binaries used by [Image Optimizer Go](https://spatie.be/docs/image-optimizer-go/v1/installation-and-setup) to optimize converted images.

## Installing Media Library Pro

Media Library Pro's upload components are not included in the Go package.
