---
title: Upgrading
weight: 5
---

The first Go release is `v0.1.0`. Later releases advance the patch version only, including deliberate breaking changes. Read the changelog and matching repository docs before upgrading.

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
- PHP has no revision column. `Revision` is a fingerprint of the stored row, so a stale save from either side still fails with `ErrConflict`. Saves write only the columns that changed and keep PHP's JSON for the rest.

The owner's `morph_many` relationship reads `owner_type` and `owner_id`, so load PHP media through `GetMedia` and the other library methods instead.
