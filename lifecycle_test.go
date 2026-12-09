package medialibrary_test

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	ml "github.com/spatie/laravel-medialibrary-go"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"
	"go.laravel.com/storage"
)

func TestImageViewsCanBeOverridden(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{ml.New()},
		Views:    fstest.MapFS{"vendor/media-library/image.html": {Data: []byte(`<figure data-id="{{.Media.ID}}"><img src="{{.URL}}"{{range .Attributes}} {{.Name}}="{{.Value}}"{{end}}></figure>`)}},
	}, laraveltest.FakeDisk("public"))
	ctx := client.Context()
	m := ml.Media{ID: 7, Name: "<portrait>", Disk: "public", OriginalPath: "7/photo.jpg"}
	markup, err := ml.From(ctx).ImageHTML(ctx, m, "", map[string]string{"data-caption": `x" onerror="alert(1)`})
	noError(t, err)
	if !strings.Contains(markup, `<figure data-id="7">`) || !strings.Contains(markup, `alt="&lt;portrait&gt;"`) || !strings.Contains(markup, `data-caption="x&#34; onerror=&#34;alert(1)"`) {
		t.Fatalf("override or escaping failed: %s", markup)
	}
}

func TestFallbacksCopyMoveRenameAndArchive(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.VersionURLs = true
		c.Profiles["article"] = ml.StaticProfile{MediaCollections: []ml.Collection{{
			Name: "default", FallbackURLs: map[string]string{"": "/fallback.jpg", "thumb": "/thumb.jpg"},
			FallbackPaths: map[string]string{"": "/fallback/path.jpg"},
		}}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "original"}
	for conversion, want := range map[string]string{"": "/fallback.jpg", "thumb": "/thumb.jpg", "banner": "/fallback.jpg"} {
		got, err := l.FirstURL(ctx, owner, "", conversion)
		noError(t, err)
		if got != want {
			t.Fatalf("fallback %q: got %q, want %q", conversion, got, want)
		}
	}
	disk, key, err := l.FirstPath(ctx, owner, "", "banner")
	noError(t, err)
	if disk != "" || key != "/fallback/path.jpg" {
		t.Fatalf("fallback path %q %q", disk, key)
	}
	m, err := l.AddMediaFromString(owner, "archive contents").UsingName(`A "quoted" name`).WithCustomProperties(map[string]any{"zip_filename_prefix": "../assets/"}).ToMediaCollection(ctx, "")
	noError(t, err)
	url, err := l.URL(ctx, m, "")
	noError(t, err)
	if !strings.Contains(url, "?v=") {
		t.Fatalf("unversioned URL %q", url)
	}
	markup, err := l.ImageHTML(ctx, m, "", map[string]string{"alt": `x" onerror="alert(1)`})
	noError(t, err)
	if !strings.Contains(markup, "&#34;") || strings.Contains(markup, `onerror="`) {
		t.Fatalf("unsafe HTML %s", markup)
	}
	for _, key := range []string{"onload", "data-\fonerror", "aria-\vonload", "data-\x00name"} {
		if _, err := l.ImageHTML(ctx, m, "", map[string]string{key: "alert(1)"}); err == nil {
			t.Fatalf("unsafe attribute %q accepted", key)
		}
	}
	other, err := l.Copy(ctx, m.ID, owner, "default", "derived")
	noError(t, err)
	if other.ID == m.ID || other.Disk != "derived" || other.Name != m.Name {
		t.Fatalf("copy %+v", other)
	}
	var output bytes.Buffer
	noError(t, l.WriteZIP(ctx, &output, []ml.Media{m, other}))
	archive, err := zip.NewReader(bytes.NewReader(output.Bytes()), int64(output.Len()))
	noError(t, err)
	if len(archive.File) != 2 || archive.File[0].Name == archive.File[1].Name {
		t.Fatalf("duplicate archive names %+v", archive.File)
	}
	for _, file := range archive.File {
		if !strings.HasPrefix(file.Name, "assets/") || strings.Contains(file.Name, "..") {
			t.Fatalf("unsafe archive path %q", file.Name)
		}
		r, err := file.Open()
		noError(t, err)
		contents, err := io.ReadAll(r)
		noError(t, err)
		noError(t, r.Close())
		if string(contents) != "archive contents" {
			t.Fatalf("archive contents %q", contents)
		}
	}
	noError(t, storage.Use(m.Disk).Put(ctx, fmt.Sprintf("%d/taken.txt", m.ID), []byte("neighbor")))
	if _, err := l.Rename(ctx, m.ID, "taken.txt"); err == nil {
		t.Fatal("rename overwrote an existing destination")
	}
	renamed, err := l.Rename(ctx, m.ID, "new.txt")
	noError(t, err)
	if exists, err := storage.Use(m.Disk).Exists(ctx, m.OriginalPath); err != nil || exists {
		t.Fatalf("old name survived %v %v", exists, err)
	}
	if renamed.FileName != "new.txt" {
		t.Fatalf("rename %+v", renamed)
	}
	moved, err := l.Move(ctx, other.ID, ml.Owner{Type: "article", ID: "destination"}, "new", "public")
	noError(t, err)
	if _, err := l.Find(ctx, other.ID); !db.IsNotFound(err) {
		t.Fatalf("moved original still exists: %v", err)
	}
	if moved.OwnerID != "destination" {
		t.Fatalf("moved owner %+v", moved.Identity())
	}
	noError(t, l.Delete(ctx, m.ID))
	neighbor, err := storage.Use(m.Disk).Get(ctx, fmt.Sprintf("%d/taken.txt", m.ID))
	noError(t, err)
	if string(neighbor) != "neighbor" {
		t.Fatalf("unrelated shared-directory file removed: %q", neighbor)
	}
}

func TestRenameMovesConversionsAndResponsiveImages(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.Processor = conversionProcessor{}
		c.Profiles["article"] = ownerProfile{}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "with-responsive"}
	m, err := l.AddMediaFromString(owner, "input").UsingFileName("photo.png").ToMediaCollection(ctx, "files")
	noError(t, err)
	noError(t, l.GenerateResponsive(ctx, m.ID, "thumb"))
	m, err = l.Find(ctx, m.ID)
	noError(t, err)
	type file struct{ disk, path string }
	files := func(m ml.Media) []file {
		list := []file{{m.Disk, m.OriginalPath}, {m.ConversionsDisk, m.GeneratedConversions["thumb"]}}
		for _, name := range []string{"", "thumb"} {
			for _, image := range m.ResponsiveImages[name] {
				list = append(list, file{m.ConversionsDisk, image.Path})
			}
		}
		return list
	}
	old := files(m)
	if len(old) != 4 {
		t.Fatalf("expected an original, a conversion and two responsive images, got %+v", old)
	}
	contents := map[file]string{}
	for _, f := range old {
		data, err := storage.Use(f.disk).Get(ctx, f.path)
		noError(t, err)
		contents[f] = string(data)
	}
	other, err := l.AddMediaFromString(owner, "other").UsingFileName("other.png").ToMediaCollection(ctx, "files")
	noError(t, err)
	taken := path.Dir(other.GeneratedConversions["thumb"]) + "/taken-thumb.png"
	noError(t, storage.Use(other.ConversionsDisk).Put(ctx, taken, []byte("neighbor")))
	if _, err := l.Rename(ctx, other.ID, "taken.png"); err == nil {
		t.Fatal("rename overwrote an existing conversion")
	}
	unchanged, err := l.Find(ctx, other.ID)
	noError(t, err)
	if unchanged.FileName != "other.png" {
		t.Fatalf("failed rename changed the record %+v", unchanged)
	}
	for _, f := range files(unchanged) {
		if exists, err := storage.Use(f.disk).Exists(ctx, f.path); err != nil || !exists {
			t.Fatalf("failed rename moved %s: %v", f.path, err)
		}
	}
	if exists, err := storage.Use(other.Disk).Exists(ctx, path.Dir(other.OriginalPath)+"/taken.png"); err != nil || exists {
		t.Fatalf("failed rename left a copy of the original: %v %v", exists, err)
	}
	renamed, err := l.Rename(ctx, m.ID, "renamed.png")
	noError(t, err)
	found, err := l.Find(ctx, m.ID)
	noError(t, err)
	if !reflect.DeepEqual(files(found), files(renamed)) {
		t.Fatalf("stored paths %+v differ from returned %+v", files(found), files(renamed))
	}
	wantNames := []string{"renamed.png", "renamed-thumb.png", "renamed___media_library_original_96_32.png", "renamed___thumb_96_32.png"}
	for i, f := range files(found) {
		if path.Base(f.path) != wantNames[i] {
			t.Fatalf("file %d renamed to %q, want %q", i, path.Base(f.path), wantNames[i])
		}
		data, err := storage.Use(f.disk).Get(ctx, f.path)
		noError(t, err)
		if string(data) != contents[old[i]] {
			t.Fatalf("%s holds %q, want %q", f.path, data, contents[old[i]])
		}
		if exists, err := storage.Use(old[i].disk).Exists(ctx, old[i].path); err != nil || exists {
			t.Fatalf("old file %s survived the rename: %v", old[i].path, err)
		}
	}
	noError(t, l.Delete(ctx, m.ID))
	for _, f := range files(found) {
		if exists, err := storage.Use(f.disk).Exists(ctx, f.path); err != nil || exists {
			t.Fatalf("delete after rename left %s: %v", f.path, err)
		}
	}
}

func TestTransactionRollbackPreservesSourcesAndDeletedFiles(t *testing.T) {
	client := application(t)
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "transaction"}
	source := filepath.Join(t.TempDir(), "input.txt")
	noError(t, os.WriteFile(source, []byte("original"), 0o600))
	rollback := errors.New("rollback")
	err := db.Transaction(ctx, func(ctx context.Context) error {
		_, err := l.AddMedia(owner, source).ToMediaCollection(ctx, "files")
		if err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("rolled back transaction removed source: %v", err)
	}
	client.AssertDatabaseCount("media", 0)
	m, err := l.AddMedia(owner, source).ToMediaCollection(ctx, "files")
	noError(t, err)
	err = db.Transaction(ctx, func(ctx context.Context) error {
		if err := l.Delete(ctx, m.ID); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	_, err = l.Find(ctx, m.ID)
	noError(t, err)
	if exists, err := storage.Use(m.Disk).Exists(ctx, m.OriginalPath); err != nil || !exists {
		t.Fatalf("rolled back deletion removed original: %v %v", exists, err)
	}
	if _, err := os.Stat(source); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("committed upload retained source: %v", err)
	}
}

type conversionProcessor struct{}

func (conversionProcessor) Supports(ml.Media) bool { return true }
func (conversionProcessor) Convert(_ context.Context, data []byte, _ ml.Media, c ml.Conversion) ([]byte, ml.ImageInfo, error) {
	return append([]byte(fmt.Sprintf("%s:%d:", c.Name, c.Width)), data...), ml.ImageInfo{Width: 96, Height: 32}, nil
}

type ownerProfile struct{}

func (ownerProfile) Collections(owner ml.Owner) []ml.Collection {
	return []ml.Collection{{Name: "files", ConversionsDisk: "derived", Responsive: owner.ID == "with-responsive"}}
}
func (ownerProfile) Conversions(m ml.Media) []ml.Conversion {
	return []ml.Conversion{{Name: "thumb", Width: len(m.OwnerID), Format: "png"}}
}

type customConversionJob struct {
	Payload ml.JobPayload `json:"payload"`
}

func (j customConversionJob) Handle(ctx context.Context) error {
	l := ml.From(ctx).OnConnection(j.Payload.Connection)
	m, err := l.Find(ctx, j.Payload.MediaID)
	if err != nil {
		return err
	}
	m.SetCustomProperty("custom_worker", true)
	if err := l.Save(ctx, &m); err != nil {
		return err
	}
	return l.PerformConversions(ctx, j.Payload.MediaID, j.Payload.Names, j.Payload.OnlyMissing)
}

type customResponsiveJob struct {
	Payload ml.JobPayload `json:"payload"`
}

func (j customResponsiveJob) Handle(ctx context.Context) error {
	l := ml.From(ctx).OnConnection(j.Payload.Connection)
	m, err := l.Find(ctx, j.Payload.MediaID)
	if err != nil {
		return err
	}
	m.SetCustomProperty("responsive_worker", true)
	if err := l.Save(ctx, &m); err != nil {
		return err
	}
	return l.GenerateResponsive(ctx, j.Payload.MediaID, "")
}

func TestReplacementJobsAndProfileThroughDatabaseWorker(t *testing.T) {
	client := queuedApplication(t, "database", func(c *ml.Config) {
		c.Processor = conversionProcessor{}
		c.QueueConnection = "database"
		c.Migrations = append(c.Migrations, db.Migration{Name: "queue_tables", Run: queue.CreateTables})
		c.Profiles["article"] = ownerProfile{}
		c.ConversionJob = ml.JobFactory{Prototype: customConversionJob{}, Make: func(payload ml.JobPayload) any {
			return customConversionJob{payload}
		}}
		c.ResponsiveJob = ml.JobFactory{Prototype: customResponsiveJob{}, Make: func(payload ml.JobPayload) any {
			return customResponsiveJob{payload}
		}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	m, err := l.AddMediaFromString(ml.Owner{Type: "article", ID: "with-responsive"}, "input").ToMediaCollection(ctx, "files")
	noError(t, err)
	if m.HasGeneratedConversion("thumb") {
		t.Fatal("queued conversion ran before the worker")
	}
	client.AssertDatabaseCount("jobs", 2)
	client.Command("queue:work database --stop-when-empty").AssertSuccessful()
	client.AssertDatabaseCount("jobs", 0)
	client.AssertDatabaseCount("failed_jobs", 0)
	m, err = l.Find(ctx, m.ID)
	noError(t, err)
	for _, key := range []string{"custom_worker", "responsive_worker"} {
		if value, ok := m.CustomProperty(key); !ok || value != true {
			t.Fatalf("custom job not executed: %s = %v, %v", key, value, ok)
		}
	}
	if !m.HasGeneratedConversion("thumb") || len(m.ResponsiveImages[""]) != 1 {
		t.Fatalf("missing worker derivatives: %+v", m)
	}
	contents, err := storage.Use(m.ConversionsDisk).Get(ctx, m.GeneratedConversions["thumb"])
	noError(t, err)
	if string(contents) != "thumb:15:input" {
		t.Fatalf("owner-aware profile was not used by worker: %q", contents)
	}
}

func TestNamedConnectionRetainsTransactionAndWorkerIsolation(t *testing.T) {
	client := queuedApplication(t, "database", func(c *ml.Config) {
		c.Processor = conversionProcessor{}
		c.Profiles["article"] = ownerProfile{}
		c.Migrations = append(c.Migrations, db.Migration{Name: "queue_tables", Run: queue.CreateTables})
	})
	ctx := client.Context()
	noError(t, ml.CreateMediaTable(db.Connection(ctx, "tenant")))
	primary := ml.From(ctx)
	tenant := primary.OnConnection("tenant")
	owner := ml.Owner{Type: "article", ID: "owner"}
	a, err := primary.AddMediaFromString(owner, "primary bytes").ToMediaCollection(ctx, "files")
	noError(t, err)
	b, err := tenant.AddMediaFromString(owner, "tenant bytes").ToMediaCollection(ctx, "files")
	noError(t, err)
	if a.ID != b.ID || a.OriginalPath == b.OriginalPath {
		t.Fatalf("test needs equal IDs and isolated files: %+v %+v", a, b)
	}
	rollback := errors.New("rollback")
	err = db.Transaction(db.Connection(ctx, "tenant"), func(ctx context.Context) error {
		if err := tenant.Delete(ctx, b.ID); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	client.Command("queue:work database --stop-when-empty").AssertSuccessful()
	client.AssertDatabaseCount("failed_jobs", 0)
	for _, tc := range []struct {
		library *ml.Library
		id      int64
		want    string
	}{{primary, a.ID, "thumb:5:primary bytes"}, {tenant, b.ID, "thumb:5:tenant bytes"}} {
		m, err := tc.library.Find(ctx, tc.id)
		noError(t, err)
		contents, err := storage.Use(m.ConversionsDisk).Get(ctx, m.GeneratedConversions["thumb"])
		noError(t, err)
		if string(contents) != tc.want {
			t.Fatalf("connection leaked: got %q, want %q", contents, tc.want)
		}
	}
}

type formatProcessor struct{}

func (formatProcessor) Supports(ml.Media) bool { return true }
func (formatProcessor) Convert(_ context.Context, _ []byte, _ ml.Media, c ml.Conversion) ([]byte, ml.ImageInfo, error) {
	return []byte(c.Format), ml.ImageInfo{Width: 1, Height: 1}, nil
}

func TestKeptOriginalFormatMatchesPHPResultExtension(t *testing.T) {
	queued := false
	client := application(t, func(c *ml.Config) {
		c.Processor = formatProcessor{}
		c.Profiles["article"] = ml.StaticProfile{MediaConversions: []ml.Conversion{
			{Name: "kept", KeepOriginalFormat: true, Queued: &queued},
			{Name: "preferred", KeepOriginalFormat: true, Format: "webp", Queued: &queued},
		}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "formats"}
	for _, tc := range []struct{ file, kept, preferred, format string }{
		{"Photo.PNG", "Photo-kept.PNG", "Photo-preferred.PNG", "png"},
		{"scan.pdf", "scan-kept.jpg", "scan-preferred.webp", "jpg"},
		{"notes", "notes-kept.jpg", "notes-preferred.webp", "jpg"},
	} {
		m, err := l.AddMediaFromString(owner, "input").UsingFileName(tc.file).ToMediaCollection(ctx, "files")
		noError(t, err)
		if got := path.Base(m.GeneratedConversions["kept"]); got != tc.kept {
			t.Fatalf("%s: kept conversion named %q, want %q", tc.file, got, tc.kept)
		}
		if got := path.Base(m.GeneratedConversions["preferred"]); got != tc.preferred {
			t.Fatalf("%s: preferred conversion named %q, want %q", tc.file, got, tc.preferred)
		}
		data, err := storage.Use(m.ConversionsDisk).Get(ctx, m.GeneratedConversions["kept"])
		noError(t, err)
		if string(data) != tc.format {
			t.Fatalf("%s: processor encoded %q, want %q", tc.file, data, tc.format)
		}
	}
}
