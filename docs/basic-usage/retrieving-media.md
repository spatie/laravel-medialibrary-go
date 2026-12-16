---
title: Retrieving media
weight: 3
---

To retrieve files from the default collection, use `GetMedia`:

```go
func files(ctx context.Context, article *Article) ([]medialibrary.Media, error) {
    owner, err := medialibrary.OwnerOf(article)
    if err != nil {
        return nil, err
    }
    return medialibrary.From(ctx).GetMedia(ctx, owner, "default")
}
```

Pass `"*"` to retrieve files across all collections. `GetMedia` returns an empty slice when no media exists. Use `HasMedia(ctx, owner, "images")` to check whether a model has media in a collection.

You can also use Laravel's relationship API. `model.Load(ctx, article, "media")` loads all attached media, and `model.Query[Article]().With("media")` eager loads it.

## URLs and paths

You can get the URL or disk path of a media item with `URL` and `Path`:

```go
func publicURL(ctx context.Context, media medialibrary.Media) (string, error) {
    return medialibrary.From(ctx).URL(ctx, media, "")
}
```

`Path(media, "")` returns the disk name and disk-relative key, not a local filename. Pass a conversion name instead of `""` to select a converted image.

`TemporaryURL` works with disks that support temporary URLs. Set `Config.VersionURLs` to `true` for cache-busting query strings based on the media's update time.

For responsive images on a private disk, use [`TemporarySrcset`](../responsive-images/getting-started-with-responsive-images.md#responsive-images-on-a-private-disk), which signs every responsive image URL. This feature is on `main` and has not been released yet. It is not included in v0.1.3.

Since grabbing the first or last item is so common, there are `First`, `FirstURL` and `Last` shortcuts on the library. Pass the result of `Last` to `URL` for its URL. `First` and `Last` return `fs.ErrNotExist` for an empty collection.

## Names and filenames

Every media item has a `Name` and a `FileName`. By default, the name is the original filename without its extension. Change the name and call `Save`:

```go
func renameDisplayName(ctx context.Context, media medialibrary.Media) error {
    media.Name = "new name"
    return medialibrary.From(ctx).Save(ctx, &media)
}
```

Set `UsingName("new name")` or `UsingFileName("otherFileName.txt")` when adding a file. To rename an existing file on disk, use `Rename(ctx, media.ID, "newFileName.jpg")` rather than changing the field directly. It moves the original, its generated conversions and its responsive images to names derived from the new filename, and updates the stored paths.

You can customize filename sanitization with `SanitizingFileName`. This replaces the default sanitizer, including its extension checks. Make sure your callback rejects unsafe filenames. Configure `DisallowedExtensions` or `AllowedExtensions` to change the default extension policy.

## Size and MIME type

`media.Size` is the file size in bytes. `media.MIMEType` contains its MIME type, such as `"image/jpeg"`.

## Deleting media

Delete a media item with `Delete`. Its original, conversions and responsive images are removed too:

```go
func deleteFile(ctx context.Context, media medialibrary.Media) error {
    return medialibrary.From(ctx).Delete(ctx, media.ID)
}
```

Deleting an owner model does not automatically delete its media in Go. Call `ClearMediaCollection(ctx, owner, "*")` in your model-deletion action when you want that behavior.

Use `ClearMediaCollection(ctx, owner, "images")` to delete every file in a collection. Pass media IDs as additional arguments to keep those items.
