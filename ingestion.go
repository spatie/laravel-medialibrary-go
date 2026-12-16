package medialibrary

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path"
	"slices"
	"strings"
	"unicode"

	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/event"
	"go.laravel.com/httpclient"
	"go.laravel.com/storage"
	"go.laravel.com/str"
)

// FileAdder is a single-use pending association. I/O starts at ToMediaCollection.
type FileAdder struct {
	library             *Library
	owner               Owner
	filename            string
	name                string
	open                func(context.Context) (io.ReadCloser, error)
	remove              func(context.Context) error
	preserve            bool
	properties          map[string]any
	manipulations       map[string][]Manipulation
	conversionsDisk     string
	responsive          bool
	copyConversionsFrom *Media
	order               *int64
	sanitize            func(string) (string, error)
	err                 error
}

func (l *Library) AddMedia(owner Owner, filename string) *FileAdder {
	return &FileAdder{library: l, owner: owner, filename: path.Base(strings.ReplaceAll(filename, "\\", "/")),
		open:   func(context.Context) (io.ReadCloser, error) { return os.Open(filename) },
		remove: func(context.Context) error { return os.Remove(filename) }}
}

func (l *Library) AddMediaFromStream(owner Owner, filename string, r io.Reader) *FileAdder {
	return &FileAdder{library: l, owner: owner, filename: filename, open: func(context.Context) (io.ReadCloser, error) { return io.NopCloser(r), nil }}
}

func (l *Library) AddMediaFromString(owner Owner, text string) *FileAdder {
	return l.AddMediaFromStream(owner, "text.txt", strings.NewReader(text))
}

func (l *Library) AddMediaFromBase64(owner Owner, filename, encoded string) *FileAdder {
	if strings.HasPrefix(encoded, "data:") {
		var ok bool
		_, encoded, ok = strings.Cut(encoded, ";base64,")
		if !ok {
			return &FileAdder{library: l, err: fmt.Errorf("medialibrary: invalid base64 data URI")}
		}
	}
	return l.AddMediaFromStream(owner, filename, base64.NewDecoder(base64.StdEncoding, strings.NewReader(encoded)))
}

func (l *Library) AddMediaFromUpload(owner Owner, file *multipart.FileHeader) *FileAdder {
	return &FileAdder{library: l, owner: owner, filename: file.Filename, open: func(context.Context) (io.ReadCloser, error) { return file.Open() }}
}

func (l *Library) AddMediaFromDisk(owner Owner, key, disk string) *FileAdder {
	return &FileAdder{library: l, owner: owner, filename: path.Base(key),
		open:   func(ctx context.Context) (io.ReadCloser, error) { return storage.Use(disk).ReadStream(ctx, key) },
		remove: func(ctx context.Context) error { return storage.Use(disk).Delete(ctx, key) }}
}

// AddMediaFromURL accepts trusted HTTP(S) URLs. Validate untrusted hosts against an allowlist to prevent SSRF.
func (l *Library) AddMediaFromURL(owner Owner, raw string) *FileAdder {
	u, err := url.Parse(raw)
	if err == nil && (u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil) {
		err = fmt.Errorf("medialibrary: URL must use HTTP or HTTPS without credentials")
	}
	name := "download"
	if u != nil && path.Base(u.Path) != "." && path.Base(u.Path) != "/" {
		name = path.Base(u.Path)
	}
	return &FileAdder{library: l, owner: owner, filename: name, err: err, open: func(ctx context.Context) (io.ReadCloser, error) { return l.config.Downloader(ctx, raw) }}
}

// DownloadURL streams through Laravel's configured HTTP client, including its fakes and timeout settings.
func DownloadURL(ctx context.Context, raw string) (io.ReadCloser, error) {
	response, err := httpclient.Stream(ctx, http.MethodGet, raw)
	if err != nil {
		return nil, err
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		response.Body.Close()
		return nil, fmt.Errorf("medialibrary: download returned HTTP %d", response.StatusCode)
	}
	return response.Body, nil
}

func (a *FileAdder) PreservingOriginal() *FileAdder                   { a.preserve = true; return a }
func (a *FileAdder) UsingName(name string) *FileAdder                 { a.name = name; return a }
func (a *FileAdder) UsingFileName(name string) *FileAdder             { a.filename = name; return a }
func (a *FileAdder) WithCustomProperties(p map[string]any) *FileAdder { a.properties = p; return a }
func (a *FileAdder) WithManipulations(m map[string][]Manipulation) *FileAdder {
	a.manipulations = m
	return a
}
func (a *FileAdder) StoringConversionsOnDisk(disk string) *FileAdder {
	a.conversionsDisk = disk
	return a
}
func (a *FileAdder) WithResponsiveImages() *FileAdder { a.responsive = true; return a }
func (a *FileAdder) SetOrder(order int64) *FileAdder  { a.order = &order; return a }
func (a *FileAdder) SanitizingFileName(fn func(string) (string, error)) *FileAdder {
	a.sanitize = fn
	return a
}

func (a *FileAdder) ToMediaCollection(ctx context.Context, collection string, disk ...string) (Media, error) {
	if a.err != nil {
		return Media{}, a.err
	}
	a.err = fmt.Errorf("medialibrary: file adder has already been used")
	if err := ctx.Err(); err != nil {
		return Media{}, err
	}
	if a.owner.Type == "" || a.owner.ID == "" {
		return Media{}, fmt.Errorf("medialibrary: save the owner before attaching files")
	}
	if collection == "" {
		collection = "default"
	}
	l := a.library
	ctx = l.context(ctx)
	c := l.collection(a.owner, collection)
	filename := a.filename
	var err error
	if a.sanitize != nil {
		filename, err = a.sanitize(filename)
	} else {
		filename, err = SanitizeFileName(filename, l.config.DisallowedExtensions, l.config.AllowedExtensions)
	}
	if err != nil {
		return Media{}, err
	}
	filename = l.config.FileName(filename, "", "")
	if !validName(filename) {
		return Media{}, ErrFileName
	}
	stream, err := a.open(ctx)
	if err != nil {
		return Media{}, err
	}
	data, readErr := io.ReadAll(io.LimitReader(stream, l.config.MaxFileSize+1))
	closeErr := stream.Close()
	if err := errors.Join(readErr, closeErr); err != nil {
		return Media{}, err
	}
	if int64(len(data)) > l.config.MaxFileSize {
		return Media{}, ErrTooLarge
	}
	if err := ctx.Err(); err != nil {
		return Media{}, err
	}
	mimeType, _, _ := strings.Cut(http.DetectContentType(data), ";")
	m := Media{UUID: str.UUID7(), OwnerType: a.owner.Type, OwnerID: a.owner.ID, CollectionName: collection, FileName: filename, Name: a.name,
		Connection: l.connection,
		MIMEType:   mimeType, Size: int64(len(data)), CustomProperties: a.properties,
		Manipulations:        a.manipulations,
		GeneratedConversions: map[string]string{}, ResponsiveImages: map[string][]ResponsiveImage{}, Placeholders: map[string]string{}}
	if m.Name == "" {
		m.Name = strings.TrimSuffix(filename, path.Ext(filename))
	}
	if len(c.AcceptsMIMETypes) > 0 && !slices.Contains(c.AcceptsMIMETypes, m.MIMEType) || c.AcceptsFile != nil && !c.AcceptsFile(m) {
		return Media{}, ErrRejected
	}
	m.Disk = l.config.Disk
	if c.Disk != "" {
		m.Disk = c.Disk
	}
	if len(disk) > 0 && disk[0] != "" {
		m.Disk = disk[0]
	}
	m.ConversionsDisk = m.Disk
	for _, candidate := range []string{l.config.ConversionsDisk, c.ConversionsDisk, a.conversionsDisk} {
		if candidate != "" {
			m.ConversionsDisk = candidate
		}
	}
	for _, name := range []string{m.Disk, m.ConversionsDisk} {
		if _, ok := config.From(ctx).Filesystems.Disks[name]; !ok {
			return Media{}, fmt.Errorf("medialibrary: disk %q is not configured", name)
		}
	}
	var written string
	err = db.Transaction(ctx, func(ctx context.Context) error {
		items, err := l.GetMedia(ctx, m.Identity(), collection)
		if err != nil {
			return err
		}
		for _, item := range items {
			if item.Order >= m.Order {
				m.Order = item.Order + 1
			}
		}
		if a.order != nil {
			m.Order = *a.order
		}
		if err := l.config.Store.Insert(ctx, &m); err != nil {
			return err
		}
		m.OriginalPath, err = l.filePath(m, "", m.FileName)
		if err != nil {
			return err
		}
		if err := storage.Use(m.Disk).WriteStream(ctx, m.OriginalPath, bytes.NewReader(data)); err != nil {
			return err
		}
		written = m.OriginalPath
		return l.config.Store.Save(ctx, &m)
	})
	if err != nil {
		if written != "" {
			err = errors.Join(err, storage.Use(m.Disk).Delete(context.WithoutCancel(ctx), written))
		}
		return Media{}, err
	}
	if !a.preserve && a.remove != nil {
		if err := db.AfterCommit(ctx, a.remove); err != nil {
			return m, err
		}
	}
	responsive := a.responsive || c.Responsive
	if a.copyConversionsFrom != nil {
		if err := l.copyConversions(ctx, *a.copyConversionsFrom, &m, responsive); err != nil {
			return m, err
		}
	}
	if err := event.Dispatch(ctx, MediaAdded{m}); err != nil {
		return m, err
	}
	var missing []string
	if a.copyConversionsFrom != nil {
		for _, conversion := range l.conversions(m) {
			if conversion.applies(m.CollectionName) && !m.HasGeneratedConversion(conversion.Name) {
				missing = append(missing, conversion.Name)
			}
		}
	}
	if a.copyConversionsFrom == nil || len(missing) > 0 {
		if err := l.Regenerate(ctx, m.ID, missing, false, false); err != nil {
			return m, err
		}
	}
	if responsive && len(m.ResponsiveImages[""]) == 0 {
		if err := l.dispatch(ctx, m.ID, nil, false, true, true); err != nil {
			return m, err
		}
	}
	if c.OnlyKeepLatest > 0 {
		items, err := l.GetMedia(ctx, m.Identity(), collection)
		if err != nil {
			return m, err
		}
		slices.SortFunc(items, func(a, b Media) int {
			if a.ID > b.ID {
				return -1
			}
			if a.ID < b.ID {
				return 1
			}
			return 0
		})
		for _, old := range items[min(c.OnlyKeepLatest, len(items)):] {
			if err := l.Delete(ctx, old.ID); err != nil {
				return m, err
			}
		}
	}
	return l.Find(ctx, m.ID)
}

// SanitizeFileName applies PHP's control, separator and extension rules.
func SanitizeFileName(filename string, blocked, allowed []string) (string, error) {
	filename = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		if unicode.IsSpace(r) || strings.ContainsRune("#/\\", r) {
			return '-'
		}
		return r
	}, filename)
	parts := strings.Split(strings.ToLower(filename), ".")
	normalize := func(value string) string { return strings.TrimLeft(strings.ToLower(value), ".") }
	for _, part := range parts[1:] {
		for _, ext := range blocked {
			if part == normalize(ext) {
				return "", ErrFileName
			}
		}
	}
	if len(allowed) > 0 && !slices.ContainsFunc(allowed, func(ext string) bool {
		return strings.TrimPrefix(strings.ToLower(path.Ext(filename)), ".") == normalize(ext)
	}) {
		return "", ErrFileName
	}
	if !validName(filename) {
		return "", ErrFileName
	}
	return filename, nil
}

func validName(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00\r\n")
}
