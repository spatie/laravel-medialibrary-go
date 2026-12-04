---
title: Naming generated files
weight: 11
---

## Naming original and conversion files

By default, original files keep their sanitized filename, and conversions are named like this:

```text
{original-file-name-without-extension}-{name-of-the-conversion}.{extension}
```

To customize how files are named, replace `Config.FileName` in your configuration callback. The function receives the filename, the conversion name and the conversion's extension, and returns the complete filename without a directory:

```go
medialibrary.New(func(cfg *medialibrary.Config) {
    cfg.FileName = func(filename, conversion, extension string) string {
        if conversion == "" {
            return medialibrary.DefaultFileName(filename, conversion, extension)
        }

        base := strings.TrimSuffix(filename, path.Ext(filename))

        return conversion + "-" + base + "." + extension
    }
})
```

The same function also names originals. For an original upload, `conversion` and `extension` are empty. `DefaultFileName` is exported, so you can fall back to it for the cases you don't want to change, as shown above. It only strips the final extension, so `archive.tar.gz` gets an `archive.tar-thumb.jpg` conversion.

To pick the filename of a single upload, use `UsingFileName` when adding the file. To replace the sanitizer for one upload, use `SanitizingFileName`. A replacement sanitizer is also responsible for blocking dangerous extensions. Whatever you return, the final name must be a single path component, otherwise adding the file returns `ErrFileName`.

## Naming responsive image files

By default, responsive images are named in this format:

```text
{original-file-name-without-extension}___{name-of-the-conversion}_{width}_{height}.jpg
```

Set `Config.ResponsiveFileName func(string) string` to change the prefix before `___`. The rest of the filename is fixed because the conversion name and dimensions are part of it.

Changing a naming function only affects files generated afterwards. It does not rename existing originals. Use `Rename` for that, and remove old conversion files with the orphan scan described in [cleaning up media](cleaning-up-media.md).
