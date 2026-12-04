package medialibrary_test

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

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
	if len(items) != 1 || items[0].Size != 9 || items[0].MIMEType != "text/plain; charset=utf-8" {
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
		c.Profiles["article"] = ml.StaticProfile{MediaCollections: []ml.Collection{{Name: "files", OnlyKeepLatest: 1, AcceptsMIMETypes: []string{"text/plain; charset=utf-8"}}}}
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
