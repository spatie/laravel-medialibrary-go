---
title: Associating files
weight: 2
---

You can associate a file with a model like this:

```go
func attachFile(ctx context.Context, article *Article, pathToFile string) (medialibrary.Media, error) {
    return medialibrary.AddMedia(ctx, article, pathToFile).
        ToMediaCollection(ctx, "default")
}
```

The file is now associated with the saved `article` and moved to the configured disk. The source file is deleted after the outermost database transaction commits. To keep it in place, chain `PreservingOriginal()`.

```go
func copyFile(ctx context.Context, article *Article, pathToFile string) (medialibrary.Media, error) {
    return medialibrary.AddMedia(ctx, article, pathToFile).
        PreservingOriginal().ToMediaCollection(ctx, "default")
}
```

You can also add a remote file by URL:

```go
func attachRemoteFile(ctx context.Context, article *Article) (medialibrary.Media, error) {
    return medialibrary.AddMediaFromURL(ctx, article, "https://example.com/mountain.jpg").
        ToMediaCollection(ctx, "images")
}
```

Only pass URLs you control or have validated against a strict host allowlist, including redirect targets. Passing user-supplied URLs directly exposes your app to SSRF.

If a file already lives on a Laravel storage disk, use `medialibrary.AddMediaFromDisk(ctx, &article, key, disk)`. The source on that disk is deleted after commit unless you preserve it.

## Attaching media to an unsaved model

Save your model first, then pass its pointer. Unlike PHP's model observer, the Go port does not defer attachments to an unsaved model. Nil owners and zero primary keys return an error from `ToMediaCollection`.

## Validating uploads

By default, filenames containing executable extensions such as `.php`, `.phtml`, `.phar` and `.htaccess` are rejected, including interior segments such as `shell.php.jpg`. Matching is case-insensitive.

Set `Config.AllowedExtensions` for a final-extension allowlist. Collection `AcceptsMIMETypes` and `AcceptsFile` apply after content sniffing. The detected MIME type is stored without parameters such as `charset`, as PHP stores it, so text files are `text/plain`. These checks do not replace request validation, antivirus scanning or application authorization.

`ErrTooLarge`, `ErrFileName` and `ErrRejected` support `errors.Is`.
