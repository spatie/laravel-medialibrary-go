---
title: Naming generated files
weight: 11
---

## Naming original and conversion files

Originals keep their sanitized filename. A conversion is named `{original-base}-{conversion}.{extension}`. Interior dots in the original base are retained.

Replace `Config.FileName func(filename, conversion, extension string) string` to customize the result. An empty conversion identifies an original upload. Return the complete filename, not a path. `DefaultFileName` is exported for partial overrides.

Use `FileAdder.UsingFileName` to select one upload's filename, or `SanitizingFileName` to replace its sanitizer. A replacement sanitizer owns the extension policy as well as normalization. All final names must remain valid single path components.

## Naming responsive image files

Responsive variants use `{base}___{conversion}_{width}_{height}.{extension}`, the same names as PHP. Variants of the original use `media_library_original` as the conversion name. The extension is that of the image the variants are made from, or `jpg` when it is not a JPEG, PNG, GIF, WebP or AVIF image. Set `Config.ResponsiveFileName func(string) string` to customize the base. Dimensions and conversion names stay in the suffix. The default base removes only the final extension.

Changing a strategy affects newly generated files. It does not rename an existing original. Use `Rename` for that, and run cleanup for old untracked outputs only after checking the selected dedicated prefix.
