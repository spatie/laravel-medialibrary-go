---
title: Moving media
weight: 7
---

Move media to another model, collection or disk:

```go
func moveFile(ctx context.Context, media medialibrary.Media, anotherModel *Article) (medialibrary.Media, error) {
    owner, err := medialibrary.OwnerOf(anotherModel)
    if err != nil {
        return medialibrary.Media{}, err
    }
    return medialibrary.From(ctx).Move(ctx, media.ID, owner, "new-collection", "s3")
}
```

`Move` creates a fresh record with a new ID and UUID, retains the name, custom properties and media-specific manipulations, and generates the destination profile's conversions. It deletes the original association only after the copy succeeds.

## Copying media

Use `Copy` to retain the original association:

```go
func copyFile(ctx context.Context, media medialibrary.Media, anotherOwner medialibrary.Owner) (medialibrary.Media, error) {
    return medialibrary.From(ctx).Copy(ctx, media.ID, anotherOwner, "images", "public",
        func(adder *medialibrary.FileAdder) {
            adder.UsingFileName("renamed.jpg").WithResponsiveImages()
        },
    )
}
```

Both methods accept optional callbacks to customize the file before saving. They operate within the library's selected database connection.

### Copying media together with its conversions

`CopyWithConversions` is available on `main` and has not been released yet. The latest tagged release does not include this feature.

The `Copy` method generates all conversions and requested responsive images of the copied media from scratch. When the model you copy to defines the same conversions as the original, you can use `CopyWithConversions` to copy the files that were already generated instead.

```go
func copyWithConversions(ctx context.Context, media medialibrary.Media, anotherOwner medialibrary.Owner) (medialibrary.Media, error) {
    return medialibrary.From(ctx).CopyWithConversions(ctx, media.ID, anotherOwner, "images", "")
}
```

On S3-compatible disks the derivative files are copied on the server, with multiple requests running at the same time. The original follows the normal ingestion path. Copied conversions do not dispatch conversion jobs or conversion events. `MediaAdded` still fires.

Conversions are matched by name and output format. A conversion is generated as usual when it was not generated for the original yet, when the destination profile defines it with another file format, or when its file cannot be copied. All conversions are generated again when the conversions of the copy are stored on a different disk than the conversions of the original. A separate conversions disk can stay the same even when the original moves to another disk. An empty legacy `ConversionsDisk` uses the source's original disk for this comparison.

Use equivalent conversion definitions on both models. Changes to dimensions, quality, manipulations or watermarks are not detected.

A conversion's responsive images and placeholder are copied only when the destination conversion requests responsive images and the source has them. If any file in that group cannot be copied, the conversion and its responsive images are generated again. Original responsive images are copied only when the destination collection or `WithResponsiveImages` requests them and the filename stays the same. Renaming generates new original responsive images. Responsive images belonging to copied conversions keep their source basenames within the copy's own directory, as in PHP.

Like `Copy`, `CopyWithConversions` accepts callbacks for renaming, custom properties and other file-adder options:

```go
func copyRenamed(ctx context.Context, media medialibrary.Media, anotherOwner medialibrary.Owner) (medialibrary.Media, error) {
    return medialibrary.From(ctx).CopyWithConversions(ctx, media.ID, anotherOwner, "images", "public",
        func(adder *medialibrary.FileAdder) {
            adder.UsingFileName("renamed.jpg").WithResponsiveImages()
        },
    )
}
```

Unlike PHP's S3 adapter, Laravel Go does not expose a disk root or per-object visibility and ACL headers. Use `Config.Prefix` for a media-library root and bucket policies for visibility. The package uses Laravel Go's storage API, which handles encoded filenames and may stream a file if the storage service cannot copy it server-side. Failed derivative groups have their partial destination files removed before generation. Cleanup errors are returned.
