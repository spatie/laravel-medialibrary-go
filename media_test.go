package medialibrary_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	ml "github.com/spatie/laravel-medialibrary-go"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/routing"
	"go.laravel.com/schema"
	"go.laravel.com/storage"
	"go.laravel.com/web"
)

func application(t *testing.T, configure ...func(*ml.Config)) *laraveltest.Client {
	t.Helper()
	return queuedApplication(t, "sync", configure...)
}

func queuedApplication(t *testing.T, connection string, configure ...func(*ml.Config)) *laraveltest.Client {
	t.Helper()
	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{ml.New(configure...)},
		Drivers:  []db.Driver{sqlite.Driver},
		Configure: func(c *config.Config, _ *config.Env) {
			c.Database.URL = "sqlite::memory:"
			c.Database.Connections = map[string]config.Connection{"tenant": {URL: "sqlite::memory:"}}
			c.Filesystems.Disks["derived"] = config.LocalDisk{Root: t.TempDir(), Mount: "/derived", Public: true}
		},
		Routes: laravel.Routes{Bare: func(r *routing.Router, _ *config.Config) {
			r.Post("/attach", func(r *web.Request) *web.Response {
				m, err := ml.From(r).AddMediaFromString(ml.Owner{Type: "article", ID: "uuid-owner"}, "from HTTP").ToMediaCollection(r, "downloads")
				if err != nil {
					return web.Fail(err)
				}
				return web.JSON(m)
			})
		}},
	}, laraveltest.RefreshDatabase, laraveltest.FakeDisk("public"), laraveltest.Queue(connection))
}

func noError(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestIngestionPersistenceOrderingAndDeletion(t *testing.T) {
	client := application(t)
	client.Post("/attach", nil).AssertOK().AssertSee("uuid-owner")
	ctx := client.Context()
	library := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "uuid-owner"}
	items, err := library.GetMedia(ctx, owner, "downloads")
	noError(t, err)
	if len(items) != 1 || items[0].Size != 9 || items[0].MIMEType != "text/plain" {
		t.Fatalf("unexpected media: %+v", items)
	}
	first := items[0]
	source := filepath.Join(t.TempDir(), "with space.txt")
	noError(t, os.WriteFile(source, []byte("second"), 0o600))
	second, err := library.AddMedia(owner, source).WithCustomProperties(map[string]any{"license": "CC0"}).ToMediaCollection(ctx, "downloads")
	noError(t, err)
	if _, err := os.Stat(source); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("source not moved: %v", err)
	}
	if second.FileName != "with-space.txt" || second.Name != "with-space" || second.Order <= first.Order {
		t.Fatalf("unexpected second: %+v", second)
	}
	stream, err := library.ReadStream(ctx, second, "")
	noError(t, err)
	data, err := io.ReadAll(stream)
	noError(t, err)
	noError(t, stream.Close())
	if string(data) != "second" {
		t.Fatalf("stored %q", data)
	}
	second.SetCustomProperty("author.name", "Ada")
	noError(t, library.Save(ctx, &second))
	stale := second
	second.Name = "changed"
	noError(t, library.Save(ctx, &second))
	stale.Name = "stale"
	if err := library.Save(ctx, &stale); !errors.Is(err, ml.ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	reloaded, err := library.Find(ctx, second.ID)
	noError(t, err)
	if name, ok := reloaded.CustomProperty("author.name"); !ok || name != "Ada" {
		t.Fatalf("custom property %v, %v", name, ok)
	}
	noError(t, library.SetOrder(ctx, owner, "downloads", []int64{second.ID, first.ID}, 7))
	items, err = library.GetMedia(ctx, owner, "downloads")
	noError(t, err)
	if items[0].ID != second.ID || items[0].Order != 7 || items[1].Order != 8 {
		t.Fatalf("order %+v", items)
	}
	noError(t, library.ClearMediaCollection(ctx, owner, "downloads", first.ID))
	if exists, err := storage.Use(second.Disk).Exists(ctx, second.OriginalPath); err != nil || exists {
		t.Fatalf("deleted file exists %v %v", exists, err)
	}
	items, err = library.GetMedia(ctx, owner, "*")
	noError(t, err)
	if len(items) != 1 || items[0].ID != first.ID {
		t.Fatalf("remaining %+v", items)
	}
}

func TestValidationBoundariesAndCollectionRetention(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.MaxFileSize = 5
		c.AllowedExtensions = []string{".TXT"}
		c.Profiles["article"] = ml.StaticProfile{MediaCollections: []ml.Collection{{Name: "files", OnlyKeepLatest: 1, AcceptsMIMETypes: []string{"text/plain"}}}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "1"}
	for _, tc := range []struct {
		name, data string
		want       error
	}{
		{"shell.PhP.txt", "ok", ml.ErrFileName}, {"image.jpg", "ok", ml.ErrFileName}, {"large.txt", "123456", ml.ErrTooLarge},
	} {
		_, err := l.AddMediaFromStream(owner, tc.name, strings.NewReader(tc.data)).ToMediaCollection(ctx, "files")
		if !errors.Is(err, tc.want) {
			t.Fatalf("%s: %v, want %v", tc.name, err, tc.want)
		}
	}
	client.AssertDatabaseCount("media", 0)
	first, err := l.AddMediaFromString(owner, "12345").ToMediaCollection(ctx, "files")
	noError(t, err)
	second, err := l.AddMediaFromString(owner, "new").ToMediaCollection(ctx, "files")
	noError(t, err)
	items, err := l.GetMedia(ctx, owner, "files")
	noError(t, err)
	if len(items) != 1 || items[0].ID != second.ID {
		t.Fatalf("retention %+v", items)
	}
	if exists, err := storage.Use(first.Disk).Exists(ctx, first.OriginalPath); err != nil || exists {
		t.Fatalf("retained old file %v %v", exists, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	_, err = l.AddMediaFromString(owner, "ok").ToMediaCollection(cancelled, "files")
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}

type CustomMedia struct {
	ml.Media
	Credit string `json:"credit"`
}

func (CustomMedia) TableName() string                 { return "custom_media" }
func (m *CustomMedia) Creating(context.Context) error { m.Credit = "custom model hook"; return nil }

func TestCustomNativeModelIsUsedForEveryOperation(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.Store = ml.NewModelStore(func(m *CustomMedia) *ml.Media { return &m.Media })
		c.Migrations = []db.Migration{{Name: "custom_media", Run: func(ctx context.Context) error {
			if err := ml.CreateTable(ctx, "custom_media"); err != nil {
				return err
			}
			return schema.Alter(ctx, "custom_media", func(t *schema.Blueprint) { t.String("credit") })
		}}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "custom"}
	m, err := l.AddMediaFromString(owner, "custom bytes").ToMediaCollection(ctx, "files")
	noError(t, err)
	row, err := model.Find[CustomMedia](ctx, m.ID)
	noError(t, err)
	if row.Credit != "custom model hook" {
		t.Fatalf("hook not used: %+v", row)
	}
	m.Name = "updated"
	noError(t, l.Save(ctx, &m))
	items, err := l.GetMedia(ctx, owner, "*")
	noError(t, err)
	if len(items) != 1 || items[0].Name != "updated" {
		t.Fatalf("custom lookup %+v", items)
	}
	noError(t, l.ClearMediaCollection(ctx, owner, "files"))
	client.AssertDatabaseCount("custom_media", 0)
}

func TestFilenameSanitizerAndWidthCalculator(t *testing.T) {
	cfg := ml.DefaultConfig()
	for _, name := range []string{"shell.php.jpg", ".htaccess", "test.PHTML", "test.phar.txt", "."} {
		if _, err := ml.SanitizeFileName(name, cfg.DisallowedExtensions, nil); !errors.Is(err, ml.ErrFileName) {
			t.Errorf("accepted %q", name)
		}
	}
	name, err := ml.SanitizeFileName("A\u00a0B#C\x00.txt", cfg.DisallowedExtensions, nil)
	noError(t, err)
	if name != "A-B-C.txt" {
		t.Fatalf("sanitized %q", name)
	}
	if got := ml.FileSizeOptimizedWidths(20000, 1000, 300); !reflect.DeepEqual(got, []int{1000, 836}) {
		t.Fatalf("widths %v", got)
	}
	if got := ml.FileSizeOptimizedWidths(10240, 101, 53); !reflect.DeepEqual(got, []int{101}) {
		t.Fatalf("small widths %v", got)
	}
}

func TestSrcsetDescribesPlaceholderLikePHP(t *testing.T) {
	client := application(t)
	ctx := client.Context()
	m := ml.Media{ID: 3, Disk: "public", ConversionsDisk: "public", OriginalPath: "3/photo.jpg",
		ResponsiveImages: map[string][]ml.ResponsiveImage{"": {{Path: "3/responsive-images/photo___media_library_original_640_480.jpg", Width: 640, Height: 480}}},
		Placeholders:     map[string]string{"": "data:image/svg+xml;base64,PHN2Zy8+"},
	}
	srcset, err := ml.From(ctx).Srcset(ctx, m, "")
	noError(t, err)
	if !strings.HasSuffix(srcset, "photo___media_library_original_640_480.jpg 640w, data:image/svg+xml;base64,PHN2Zy8+ 32w") {
		t.Fatalf("srcset %q", srcset)
	}
}

func TestTemporaryResponsiveImagesUseTheirStoredDiskAndPaths(t *testing.T) {
	for _, conversion := range []string{"", "thumb"} {
		for _, conversionsDisk := range []string{"", "originals", "variants"} {
			for _, lifetime := range []time.Duration{0, 30 * time.Minute} {
				t.Run(fmt.Sprintf("%s/%s/%s", conversion, conversionsDisk, lifetime), func(t *testing.T) {
					client := laraveltest.New(t, laravel.Options{
						Packages: []laravel.Package{ml.New(func(cfg *ml.Config) {
							cfg.TemporaryURLLifetime = 7 * time.Minute
							cfg.URL = func(context.Context, ml.Media, string) (string, error) {
								return "https://cdn.test/public.jpg", nil
							}
						})},
						Configure: func(cfg *config.Config, _ *config.Env) {
							cfg.Filesystems.Disks["originals"] = config.LocalDisk{Root: t.TempDir(), Mount: "/originals"}
							cfg.Filesystems.Disks["variants"] = config.LocalDisk{Root: t.TempDir(), Mount: "/variants"}
						},
					})
					now := time.Date(2030, 3, 4, 12, 0, 0, 0, time.UTC)
					client.TravelTo(now)
					ctx := client.Context()
					l := ml.From(ctx)
					m := ml.Media{Disk: "originals", ConversionsDisk: conversionsDisk,
						ResponsiveImages: map[string][]ml.ResponsiveImage{conversion: {
							{Path: "custom/42/responsive-images/tést photo_640.jpg", Width: 640, Height: 480},
							{Path: "custom/42/responsive-images/small_237.jpg", Width: 237, Height: 178},
						}},
						Placeholders: map[string]string{conversion: "data:image/svg+xml;base64,PHN2Zy8+", "missing": "unused"},
					}
					storedDisk := conversionsDisk
					if storedDisk == "" {
						storedDisk = "originals"
					}
					for i, image := range m.ResponsiveImages[conversion] {
						noError(t, storage.Use(storedDisk).Put(ctx, image.Path, []byte(fmt.Sprintf("variant %d", i))))
					}
					urls, err := l.ResponsiveImageTemporaryURLs(ctx, m, conversion, lifetime, nil)
					noError(t, err)
					if len(urls) != 2 {
						t.Fatalf("URLs %v", urls)
					}
					wantLifetime := lifetime
					if wantLifetime == 0 {
						wantLifetime = 7 * time.Minute
					}
					for i, raw := range urls {
						u, err := url.Parse(raw)
						noError(t, err)
						if u.Path != "/"+storedDisk+"/"+m.ResponsiveImages[conversion][i].Path || u.Query().Get("expires") != strconv.FormatInt(now.Add(wantLifetime).Unix(), 10) {
							t.Fatalf("signed URL %q", raw)
						}
						client.Get(raw).AssertOK().AssertSee(fmt.Sprintf("variant %d", i))
						client.Get(u.EscapedPath()).AssertNotFound()
					}
					want := urls[0] + " 640w, " + urls[1] + " 237w"
					srcset, err := l.TemporarySrcset(ctx, m, conversion, lifetime, nil)
					noError(t, err)
					if srcset != want+", "+m.Placeholders[conversion]+" 32w" {
						t.Fatalf("srcset %q", srcset)
					}
					delete(m.Placeholders, conversion)
					srcset, err = l.TemporarySrcset(ctx, m, conversion, lifetime, nil)
					noError(t, err)
					if srcset != want {
						t.Fatalf("srcset without placeholder %q", srcset)
					}
					empty, err := l.ResponsiveImageTemporaryURLs(ctx, m, "missing", lifetime, nil)
					noError(t, err)
					emptySrcset, err := l.TemporarySrcset(ctx, m, "missing", lifetime, nil)
					noError(t, err)
					if len(empty) != 0 || emptySrcset != "" {
						t.Fatalf("missing conversion: %v, %q", empty, emptySrcset)
					}
					options := map[string]string{"ResponseContentType": "image/jpeg"}
					_, err = l.ResponsiveImageTemporaryURLs(ctx, m, conversion, lifetime, options)
					if !errors.Is(err, errors.ErrUnsupported) {
						t.Fatalf("disk options error %v", err)
					}
					_, err = l.TemporarySrcset(ctx, m, conversion, lifetime, options)
					if !errors.Is(err, errors.ErrUnsupported) {
						t.Fatalf("srcset disk options error %v", err)
					}
					client.Travel(wantLifetime + time.Second).Get(urls[0]).AssertNotFound()
				})
			}
		}
	}
}

func TestTemporaryResponsiveImagesPreferCustomSigner(t *testing.T) {
	for _, conversion := range []string{"", "thumb"} {
		t.Run(conversion, func(t *testing.T) {
			signingError := errors.New("signer unavailable")
			client := application(t, func(cfg *ml.Config) {
				cfg.TemporaryURLLifetime = 11 * time.Minute
				if conversion != "" {
					cfg.URL = func(context.Context, ml.Media, string) (string, error) {
						return "https://cdn.test/public.jpg", nil
					}
				}
				cfg.ResponsiveImageTemporaryURL = func(ctx context.Context, m ml.Media, conversion string, image ml.ResponsiveImage, lifetime time.Duration, options map[string]string) (string, error) {
					if options["fail"] == image.Path {
						return "", signingError
					}
					return fmt.Sprintf("https://cdn.test/%s/%s/%s?ttl=%d&type=%s", m.UUID, conversion, url.PathEscape(image.Path), int(lifetime.Seconds()), url.QueryEscape(options["ResponseContentType"])), ctx.Err()
				}
			})
			ctx := client.Context()
			l := ml.From(ctx)
			m := ml.Media{UUID: "photo", Disk: "not-configured", ConversionsDisk: "also-not-configured",
				ResponsiveImages: map[string][]ml.ResponsiveImage{conversion: {{Path: "custom/large.jpg", Width: 711}, {Path: "custom/small.jpg", Width: 319}}},
				Placeholders:     map[string]string{conversion: "data:image/svg+xml;base64,PHN2Zy8+"},
			}
			options := map[string]string{"ResponseContentType": "image/jpeg"}
			for _, lifetime := range []time.Duration{0, 30 * time.Minute} {
				seconds := 1800
				if lifetime == 0 {
					seconds = 660
				}
				want := []string{
					fmt.Sprintf("https://cdn.test/photo/%s/custom%%2Flarge.jpg?ttl=%d&type=image%%2Fjpeg", conversion, seconds),
					fmt.Sprintf("https://cdn.test/photo/%s/custom%%2Fsmall.jpg?ttl=%d&type=image%%2Fjpeg", conversion, seconds),
				}
				urls, err := l.ResponsiveImageTemporaryURLs(ctx, m, conversion, lifetime, options)
				noError(t, err)
				if !reflect.DeepEqual(urls, want) {
					t.Fatalf("URLs %v, want %v", urls, want)
				}
				srcset, err := l.TemporarySrcset(ctx, m, conversion, lifetime, options)
				noError(t, err)
				if srcset != want[0]+" 711w, "+want[1]+" 319w, "+m.Placeholders[conversion]+" 32w" {
					t.Fatalf("custom srcset %q", srcset)
				}
			}
			options["fail"] = "custom/small.jpg"
			urls, err := l.ResponsiveImageTemporaryURLs(ctx, m, conversion, 0, options)
			if !errors.Is(err, signingError) || urls != nil {
				t.Fatalf("failed signing returned %v, %v", urls, err)
			}
			srcset, err := l.TemporarySrcset(ctx, m, conversion, 0, options)
			if !errors.Is(err, signingError) || srcset != "" {
				t.Fatalf("failed srcset returned %q, %v", srcset, err)
			}
		})
	}
}
