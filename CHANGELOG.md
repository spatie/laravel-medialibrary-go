# Changelog

All notable changes will be documented here.

## v0.1.3 - 2026-12-09

- Add PHPStore for reading and writing media rows shared with PHP, preserving PHP's metadata representation and detecting stale Go writes.
- Move generated conversions and responsive images when renaming media, with destination checks and cleanup if saving fails.
- Remove replaced responsive variants after regeneration, including old filenames left by PHP-side renames, without deleting reused paths or unrelated files.
- Cover PHP fixtures, separate disks, real PNG conversions, reloads, URLs, copy, move and deletion with regression tests.
- Document shared PHP table setup, schema ownership, configuration requirements and limitations.

## v0.1.1 - 2026-12-03

- Make Media a native Laravel Go model with polymorphic relationships and model-first attachment functions.
- Preserve existing data through a forward migration from JSON snapshots to native columns. Custom model stores now embed Media rather than Record.
- Render images through the overridable native media-library::image view while retaining attribute validation and escaping.
- Reject ASCII control characters in custom HTML attribute names, including form feeds that browsers treat as attribute separators.
- Bound inherited output-pipe waits for native generators and ImageMagick delegates.
- Update model, migration, customization and upgrade documentation.

## v0.1.0 - 2026-12-03

- Initial Go port of Media Library with Laravel Go package registration.
- File ingestion, collections, configurable native models, custom properties, ordering, disk routing, copy, move, rename and exact-file deletion.
- Replaceable collection profiles, serialized conversion and responsive jobs, explicit database connection routing and maintenance commands.
- Default processing through released Image Go and Image Optimizer Go modules, configurable generators and a trusted full-image callback.
- Raster, SVG, PDF and video conversions, responsive JPEG variants and blurred placeholders.
- Go module archive compatibility checked by the CI and release test suite.
- PHP documentation chapter hierarchy adapted for the Go API.
