---
title: Upgrading
weight: 5
---

The first Go release is `v0.1.0`. Later releases advance the patch version only, including deliberate breaking changes. Read the changelog and matching repository docs before upgrading.

## Upgrading from v0.1.5 to v0.1.6

This release requires Laravel Go v0.7.0. Apply the [v0.6 and v0.7 migration steps](https://github.com/laravel/go-framework/blob/v0.7.0/docs/upgrade.md) in order. The built-in media model explicitly uses the `media` table, so the new inflection rules do not rename it. Review inferred names on application models and resource routes, optional command and job methods, and decimal comparisons. No Media Library database migration is needed.

## Upgrading from v0.1.4 to v0.1.5

This release requires Laravel Go v0.5.0. Follow the framework's [v0.5 upgrade guide](https://github.com/laravel/go-framework/blob/v0.5.0/docs/upgrade.md#v0-5-0), including the context argument on mailables and notifications. Lost database connections now trigger one query retry outside transactions, including writes. Protect application writes that must not repeat with a unique index or equivalent idempotency protection. No Media Library database migration is needed.

## Upgrading from v0.1.3 to v0.1.4

This release requires Laravel Go v0.4.0. Follow the framework's [upgrade guide](https://github.com/laravel/go-framework/blob/v0.4.0/docs/upgrade.md) when upgrading an application. No Media Library database migration is needed.

- Temporary responsive-image URLs are now available through `TemporarySrcset`, `ResponsiveImageTemporaryURLs` and `Config.ResponsiveImageTemporaryURL` for private disks and custom signers.
- `CopyWithConversions` can copy generated conversions and eligible responsive images. Use equivalent conversion definitions on both models. Missing or uncopyable derivatives fall back to generation.

## Upgrading from v0.1.2 to v0.1.3

No database migration is needed for applications using the native Go store.

- `NewPHPStore("media")` opts into sharing PHP's media table. Disable the package migrations and mirror the PHP storage and conversion configuration as described below. The default store still uses Go's schema.
- `Rename` now moves generated conversions and responsive images along with the original, including files on a separate conversions disk. Reloaded paths and URLs point at the renamed files. Missing derivatives do not prevent renaming, matching PHP's conversion behavior.
- Regenerating responsive images now removes previously tracked variants that the new set replaces, after the metadata commits. Reused paths and unrelated files remain intact. This also handles rows renamed by PHP, whose responsive files can still have their old base names. Files that were already untracked before this upgrade need a separate orphan scan with a dedicated `Prefix`.

## Upgrading from v0.1.1 to v0.1.2

No database migration is needed for this release.

- Detected MIME types no longer include parameters such as `charset`. Change collection rules that expect `text/plain; charset=utf-8` to `text/plain`.
- `KeepOriginalFormat` takes precedence over `Format` for JPG, JPEG, PJPG, PNG, GIF, WebP and AVIF originals, preserving extension case. Other originals use `Format`, or JPEG when it is empty.
- Newly generated responsive images preserve the source image's format and extension case instead of always using JPEG. Variants of originals use `media_library_original` in their filenames, matching PHP. Existing stored paths remain readable. Regeneration writes the new names, so check the orphan scan before removing old outputs.
- Tiny placeholders now use a `32w` descriptor in `srcset`, matching PHP.
- Metadata columns accept PHP's empty JSON array `[]` as an empty map. This does not add support for PHP's media table schema.

## Upgrading from v0.1.0 to v0.1.1

- `Media` is now the native model. Replace embedded `Record` with `medialibrary.Media`, and return `&m.Media` from `NewModelStore` callbacks.
- Declare owner relationships as `Media []medialibrary.Media` with `model:"morph_many,name=owner"`. Use package functions such as `AddMedia(ctx, &article, path)`, then load through Laravel's model API.
- `Media.Owner` is the inverse polymorphic relationship. Use `OwnerType`, `OwnerID` or `Identity()` for the low-level identity. Register your owner types in `laravel.Options.Morphs` before loading the inverse.
- Metadata maps use `JSONMap[V]`, which supports ordinary indexing and native JSON database columns. Most map literals and assignments remain unchanged.
- Back up your database, deploy the new code and run `laravel migrate` before serving requests or restarting workers. The new forward migration copies existing JSON metadata into native columns and drops the old `data` column. IDs, ownership, order, revisions and timestamps are retained. Stop old workers during the upgrade because they still expect `data`.
- For custom tables, retain existing migrations and add a new migration calling `UpgradeTable(ctx, "custom_media")`. New custom tables use `CreateTable`.
- `ImageHTML` uses the overridable native `media-library::image` view. It keeps the attribute allowlist and escapes attribute values. Custom URL strategies must return safe application URLs.

## Coming from PHP

Existing PHP media tables are not migrated automatically. A Go application that shares its database and disks with a PHP application can read and write the PHP `media` table directly through `PHPStore`:

```go
func sharePHPMedia(cfg *medialibrary.Config) {
    cfg.Store = medialibrary.NewPHPStore("media")
    cfg.Migrations = nil
}
```

The PHP application keeps owning the table, so the package migrations are not registered. Rows written by either application can be read and changed by the other:

- `model_type` and `model_id` hold the owner. Give owner models a `MorphName` method returning PHP's morph name, such as `App\Models\Article` or a morph map alias, and register profiles under that name.
- PHP stores only whether a conversion was generated. Both applications derive its file from the conversion definition, so mirror the PHP conversions in the profile, including `Collections`, `Format` and `KeepOriginalFormat`. An unknown conversion is assumed to be a JPEG, like PHP's default.
- Paths follow PHP's default path generator, `{prefix}/{id}/`, `conversions/` and `responsive-images/`. `OnConnection` does not add a `connections` directory for these rows. Disks whose PHP configuration has a `root` need the same root in Go, for example through a custom `PathGenerator`.
- Responsive images and their placeholder use PHP's `media_library_original` format. Manipulations are stored with spatie/image's argument names. Operations without a Go equivalent are kept and fail when a conversion runs in Go.
- PHP has no revision column. `Revision` is a fingerprint of the stored row, so Go rejects stale saves with `ErrConflict`, including after PHP changes the row. This does not add conflict detection to PHP's own saves. Saves write only the columns that changed and keep PHP's JSON for the rest.

The owner's `morph_many` relationship reads `owner_type` and `owner_id`, so load PHP media through `GetMedia` and the other library methods instead.

PHP leaves responsive filenames unchanged when renaming media. Go moves the responsive files and updates their stored URLs too. Both applications read those URLs from the row, so Go can also read and regenerate responsive images left under old names by PHP.

MySQL's JSON columns can reorder manipulation keys. Avoid relying on the order of several manipulations stored in one PHP JSON object on MySQL.
