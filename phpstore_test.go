package medialibrary_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image/png"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	ml "github.com/spatie/laravel-medialibrary-go"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/schema"
	"go.laravel.com/storage"
)

const galleryType = `App\Models\Gallery`

type Gallery struct {
	ID int64 `json:"id"`
}

func (Gallery) MorphName() string { return galleryType }

type phpFixture struct {
	Rows []map[string]any `json:"rows"`
	PHP  map[string]struct {
		Original   string   `json:"original"`
		Thumb      string   `json:"thumb"`
		Responsive []string `json:"responsive"`
	} `json:"php"`
}

func loadPHPFixture(t *testing.T) phpFixture {
	t.Helper()
	data, err := os.ReadFile("testdata/php-media.json")
	noError(t, err)
	var fixture phpFixture
	noError(t, json.Unmarshal(data, &fixture))
	return fixture
}

func createPHPMediaTable(ctx context.Context) error {
	return schema.Create(ctx, "media", func(t *schema.Blueprint) {
		t.ID()
		t.Morphs("model")
		t.UUID("uuid").Nullable().Unique()
		t.String("collection_name")
		t.String("name")
		t.String("file_name")
		t.String("mime_type").Nullable()
		t.String("disk")
		t.String("conversions_disk").Nullable()
		t.BigInteger("size").Unsigned()
		t.JSON("manipulations")
		t.JSON("custom_properties")
		t.JSON("generated_conversions")
		t.JSON("responsive_images")
		t.Integer("order_column").Unsigned().Nullable().Index()
		t.Timestamps()
	})
}

type phpFixtureProcessor struct{}

func (phpFixtureProcessor) Supports(m ml.Media) bool { return strings.HasPrefix(m.MIMEType, "image/") }
func (phpFixtureProcessor) Convert(_ context.Context, _ []byte, _ ml.Media, c ml.Conversion) ([]byte, ml.ImageInfo, error) {
	if c.Width == 0 {
		return nil, ml.ImageInfo{Width: 400, Height: 200}, nil
	}
	return []byte(c.Format), ml.ImageInfo{Width: c.Width, Height: c.Width / 2}, nil
}

func phpApplication(t *testing.T, fixture phpFixture, configure ...func(*ml.Config)) *laraveltest.Client {
	t.Helper()
	thumb := ml.Conversion{Name: "thumb", KeepOriginalFormat: true, Fit: "contain", Width: 300, Height: 300}
	setup := func(c *ml.Config) {
		c.Store = ml.NewPHPStore("media")
		c.Disk = "galleries"
		c.QueueConversions = false
		c.Processor = phpFixtureProcessor{}
		c.Placeholder = nil
		c.Widths = func(int64, int, int) []int { return []int{400, 200} }
		c.Profiles[galleryType] = ml.StaticProfile{
			MediaCollections: []ml.Collection{{Name: "image", OnlyKeepLatest: 1}, {Name: "photos", Responsive: true}},
			MediaConversions: []ml.Conversion{thumb, {Name: "banner", Collections: []string{"photos"}, Fit: "crop", Width: 160, Height: 60}},
		}
		c.Profiles[`App\Models\Brand`] = ml.StaticProfile{MediaConversions: []ml.Conversion{thumb}}
		c.Migrations = []db.Migration{
			{Name: "create_media_table", Run: createPHPMediaTable},
			{Name: "seed_php_media", Run: func(ctx context.Context) error {
				for _, row := range fixture.Rows {
					if err := db.Table("media").Insert(ctx, db.Values(row)); err != nil {
						return err
					}
				}
				return nil
			}},
		}
	}
	return laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{ml.New(append([]func(*ml.Config){setup}, configure...)...)},
		Drivers:  []db.Driver{sqlite.Driver},
		Configure: func(c *config.Config, _ *config.Env) {
			c.Database.URL = "sqlite::memory:"
			for _, disk := range []string{"galleries", "brands"} {
				c.Filesystems.Disks[disk] = config.LocalDisk{Root: t.TempDir(), Mount: "/" + disk, Public: true}
			}
		},
	}, laraveltest.RefreshDatabase, laraveltest.FakeDisk("galleries"), laraveltest.FakeDisk("brands"))
}

func rawColumn(t *testing.T, ctx context.Context, id int64, column string) string {
	t.Helper()
	var rows []struct {
		Value string `db:"value"`
	}
	noError(t, db.Table("media").Select(column+" as value").WhereEq("id", id).GetInto(ctx, &rows))
	if len(rows) != 1 {
		t.Fatalf("media %d not found", id)
	}
	return rows[0].Value
}

func TestPHPStoreReadsMediaWrittenByPHP(t *testing.T) {
	fixture := loadPHPFixture(t)
	client := phpApplication(t, fixture)
	ctx := client.Context()
	l := ml.From(ctx)
	for id, want := range fixture.PHP {
		var key int64
		noError(t, json.Unmarshal([]byte(id), &key))
		m, err := l.Find(ctx, key)
		noError(t, err)
		if m.OriginalPath != want.Original || m.GeneratedConversions["thumb"] != want.Thumb {
			t.Fatalf("media %s: paths %q %q, PHP uses %q %q", id, m.OriginalPath, m.GeneratedConversions["thumb"], want.Original, want.Thumb)
		}
		var names []string
		for _, image := range m.ResponsiveImages[""] {
			if path.Dir(image.Path) != path.Dir(want.Original)+"/responsive-images" {
				t.Fatalf("media %s: responsive image stored at %q", id, image.Path)
			}
			names = append(names, path.Base(image.Path))
		}
		if len(names) != len(want.Responsive) || len(names) > 0 && !reflect.DeepEqual(names, want.Responsive) {
			t.Fatalf("media %s: responsive images %v, PHP uses %v", id, names, want.Responsive)
		}
	}
	photo, err := l.First(ctx, ml.Owner{Type: galleryType, ID: "2"}, "photos")
	noError(t, err)
	if photo.ID != 2 || photo.Disk != "galleries" || photo.ConversionsDisk != "galleries" || photo.MIMEType != "image/jpeg" || photo.Order != 1 || photo.UUID == "" || photo.CreatedAt.IsZero() {
		t.Fatalf("unexpected PHP media %+v", photo)
	}
	if photo.HasGeneratedConversion("banner") {
		t.Fatal("a conversion PHP marked as not generated was reported as generated")
	}
	if value, ok := photo.CustomProperty("credit.name"); !ok || value != "Archive" {
		t.Fatalf("custom property %v %v", value, ok)
	}
	images := photo.ResponsiveImages[""]
	if images[1].Width != 1338 || images[1].Height != 753 || !strings.HasPrefix(photo.Placeholders[""], "data:image/svg+xml;base64,") {
		t.Fatalf("responsive metadata %+v %q", images, photo.Placeholders[""])
	}
	wantManipulations := map[string][]ml.Manipulation{
		"banner": {{Operation: "flip", Mode: "horizontal"}, {Operation: "blur", Arguments: []float64{3}}},
		"*":      {{Operation: "orientation", Arguments: []float64{90}}},
	}
	if !reflect.DeepEqual(map[string][]ml.Manipulation(photo.Manipulations), wantManipulations) {
		t.Fatalf("manipulations %+v", photo.Manipulations)
	}
	srcset, err := l.Srcset(ctx, photo, "")
	noError(t, err)
	if !strings.Contains(srcset, "Harbour-View___media_library_original_1120_630.JPG 1120w") {
		t.Fatalf("srcset %q", srcset)
	}
	brand, err := l.First(ctx, ml.Owner{Type: `App\Models\Brand`, ID: "12"}, "image")
	noError(t, err)
	if brand.ID != 4 {
		t.Fatalf("owner lookup by PHP morph name and integer key returned %+v", brand)
	}
}

func TestPHPStoreKeepsColumnsItDoesNotChange(t *testing.T) {
	fixture := loadPHPFixture(t)
	client := phpApplication(t, fixture)
	ctx := client.Context()
	l := ml.From(ctx)
	before := map[string]string{}
	for _, column := range []string{"manipulations", "custom_properties", "generated_conversions", "responsive_images", "uuid"} {
		before[column] = rawColumn(t, ctx, 2, column)
	}
	m, err := l.Find(ctx, 2)
	noError(t, err)
	m.Name = "Renamed in Go"
	noError(t, l.Save(ctx, &m))
	if rawColumn(t, ctx, 2, "name") != "Renamed in Go" {
		t.Fatal("name was not saved")
	}
	for column, value := range before {
		if got := rawColumn(t, ctx, 2, column); got != value {
			t.Fatalf("%s rewritten from %s to %s", column, value, got)
		}
	}
	m.SetCustomProperty("credit.year", 2025)
	noError(t, l.Save(ctx, &m))
	var custom map[string]any
	noError(t, json.Unmarshal([]byte(rawColumn(t, ctx, 2, "custom_properties")), &custom))
	if custom["credit"].(map[string]any)["year"] != float64(2025) || custom["featured"] != true {
		t.Fatalf("custom properties %v", custom)
	}
	if rawColumn(t, ctx, 2, "generated_conversions") != before["generated_conversions"] {
		t.Fatal("an unrelated column was rewritten")
	}
	_, err = db.Table("media").WhereEq("id", 1).Update(ctx, db.Values{"manipulations": `{"thumb":{"fit":["crop",300,200],"border":[4,"overlay","ff0000"],"crop":{"position":"topLeft","width":30,"height":20}}}`})
	noError(t, err)
	logo, err := l.Find(ctx, 1)
	noError(t, err)
	want := []ml.Manipulation{
		{Operation: "fit", Mode: "crop", Arguments: []float64{300, 200}},
		{Operation: "border", Mode: "overlay", Color: "ff0000", Arguments: []float64{4}},
		{Operation: "crop", Mode: "NorthWest", Arguments: []float64{30, 20}},
	}
	if !reflect.DeepEqual(logo.Manipulations["thumb"], want) {
		t.Fatalf("positional PHP manipulations %+v", logo.Manipulations["thumb"])
	}
}

func TestPHPStoreWritesRowsShapedLikePHP(t *testing.T) {
	client := phpApplication(t, phpFixture{})
	ctx := client.Context()
	gallery := &Gallery{ID: 7}
	m, err := ml.AddMediaFromString(ctx, gallery, "pixels").UsingFileName("Photo.PNG").WithCustomProperties(map[string]any{"credit": map[string]any{"name": "Studio"}}).WithManipulations(map[string][]ml.Manipulation{
		"*":      {{Operation: "orientation", Arguments: []float64{90}}},
		"banner": {{Operation: "flip", Mode: "vertical"}, {Operation: "crop", Mode: "NorthWest", Arguments: []float64{10, 5}}, {Operation: "manual-crop", Arguments: []float64{1, 2, 3, 4}}},
	}).ToMediaCollection(ctx, "photos")
	noError(t, err)
	_, err = db.Table("media").WhereEq("id", m.ID).Update(ctx, db.Values{"mime_type": "image/png"})
	noError(t, err)
	l := ml.From(ctx)
	noError(t, l.Regenerate(ctx, m.ID, nil, false, false))
	_, err = db.Table("media").WhereEq("id", m.ID).Update(ctx, db.Values{"responsive_images": "[]"})
	noError(t, err)
	noError(t, l.GenerateResponsive(ctx, m.ID, ""))
	m, err = l.Find(ctx, m.ID)
	noError(t, err)
	for column, want := range map[string]string{
		"model_type":            galleryType,
		"model_id":              "7",
		"collection_name":       "photos",
		"disk":                  "galleries",
		"conversions_disk":      "galleries",
		"file_name":             "Photo.PNG",
		"custom_properties":     `{"credit":{"name":"Studio"}}`,
		"generated_conversions": `{"banner":true,"thumb":true}`,
		"responsive_images":     `{"media_library_original":{"urls":["Photo___media_library_original_400_200.PNG","Photo___media_library_original_200_100.PNG"]}}`,
		"manipulations":         `{"*":{"orientation":{"orientation":90}},"banner":{"flip":{"flip":"vertical"},"crop":{"width":10,"height":5,"position":"topLeft"},"manualCrop":{"width":1,"height":2,"x":3,"y":4}}}`,
	} {
		if got := rawColumn(t, ctx, m.ID, column); got != want {
			t.Fatalf("%s is %s, PHP expects %s", column, got, want)
		}
	}
	prefix := path.Dir(m.OriginalPath)
	for _, file := range []string{prefix + "/Photo.PNG", prefix + "/conversions/Photo-thumb.PNG", prefix + "/conversions/Photo-banner.jpg", prefix + "/responsive-images/Photo___media_library_original_200_100.PNG"} {
		if exists, err := storage.Use("galleries").Exists(ctx, file); err != nil || !exists {
			t.Fatalf("%s missing: %v", file, err)
		}
	}
	if m.OriginalPath != prefix+"/Photo.PNG" || prefix != rawColumn(t, ctx, m.ID, "id") {
		t.Fatalf("original stored at %q", m.OriginalPath)
	}
	if !reflect.DeepEqual(m.Manipulations["banner"][1], ml.Manipulation{Operation: "crop", Mode: "NorthWest", Arguments: []float64{10, 5}}) {
		t.Fatalf("manipulations did not round-trip: %+v", m.Manipulations)
	}
}

func TestPHPStoreRejectsWritesAfterPHPChangedTheRow(t *testing.T) {
	client := phpApplication(t, loadPHPFixture(t))
	ctx := client.Context()
	l := ml.From(ctx)
	m, err := l.Find(ctx, 1)
	noError(t, err)
	_, err = db.Table("media").WhereEq("id", 1).Update(ctx, db.Values{"custom_properties": `{"edited":"in PHP"}`})
	noError(t, err)
	m.Name = "stale"
	if err := l.Save(ctx, &m); !errors.Is(err, ml.ErrConflict) {
		t.Fatalf("stale save returned %v", err)
	}
	stale := m
	m, err = l.Find(ctx, 1)
	noError(t, err)
	if value, _ := m.CustomProperty("edited"); value != "in PHP" {
		t.Fatalf("PHP write lost: %+v", m.CustomProperties)
	}
	noError(t, l.Delete(ctx, m.ID))
	client.AssertDatabaseCount("media", 3)
	if _, err := l.Find(ctx, stale.ID); !db.IsNotFound(err) {
		t.Fatalf("deleted media still found: %v", err)
	}
	if _, err := ml.NewPHPStore("media").Find(ctx, 2); err == nil {
		t.Fatal("an unregistered store derived paths without a library")
	}
}

type phpRenameSnapshot struct {
	Row         map[string]any      `json:"row"`
	Files       []string            `json:"files"`
	Original    string              `json:"original"`
	Conversions map[string]string   `json:"conversions"`
	Responsive  map[string][]string `json:"responsive"`
}

// loadPHPRename reads media that spatie/laravel-medialibrary 11 wrote and then renamed by changing file_name.
func loadPHPRename(t *testing.T) (before, after phpRenameSnapshot) {
	t.Helper()
	data, err := os.ReadFile("testdata/php-rename.json")
	noError(t, err)
	var fixture struct{ Before, After phpRenameSnapshot }
	noError(t, json.Unmarshal(data, &fixture))
	return fixture.Before, fixture.After
}

func diskFiles(t *testing.T, ctx context.Context, disk string) []string {
	t.Helper()
	var files []string
	for file, err := range storage.Use(disk).AllFiles(ctx, "") {
		noError(t, err)
		files = append(files, file)
	}
	slices.Sort(files)
	return files
}

func renamedResponsive(file, base string) string {
	return strings.Replace(file, "Photo___", base+"___", 1)
}

func TestPHPStoreRenamesFilesLikePHP(t *testing.T) {
	before, after := loadPHPRename(t)
	client := phpApplication(t, phpFixture{Rows: []map[string]any{before.Row}})
	ctx := client.Context()
	l := ml.From(ctx)
	for _, file := range before.Files {
		noError(t, storage.Use("galleries").Put(ctx, file, []byte(file)))
	}
	renamed, err := l.Rename(ctx, 1, after.Row["file_name"].(string))
	noError(t, err)
	if renamed.OriginalPath != after.Original {
		t.Fatalf("original renamed to %q, PHP uses %q", renamed.OriginalPath, after.Original)
	}
	moved := map[string]string{before.Original: after.Original}
	for name, p := range after.Conversions {
		if renamed.GeneratedConversions[name] != p {
			t.Fatalf("conversion %s renamed to %q, PHP uses %q", name, renamed.GeneratedConversions[name], p)
		}
		moved[before.Conversions[name]] = p
	}
	var want []string
	for _, file := range after.Files {
		if strings.Contains(file, "/responsive-images/") {
			moved[file] = renamedResponsive(file, "Renamed")
			file = moved[file]
		}
		want = append(want, file)
	}
	slices.Sort(want)
	if got := diskFiles(t, ctx, "galleries"); !reflect.DeepEqual(got, want) {
		t.Fatalf("files after rename:\n%v\nwant:\n%v", got, want)
	}
	for from, to := range moved {
		contents, err := storage.Use("galleries").Get(ctx, to)
		noError(t, err)
		if string(contents) != from {
			t.Fatalf("%s holds %q, want the contents of %s", to, contents, from)
		}
	}
	for _, column := range []string{"file_name", "generated_conversions"} {
		if got := rawColumn(t, ctx, 1, column); got != after.Row[column] {
			t.Fatalf("%s is %s, PHP writes %s", column, got, after.Row[column])
		}
	}
	var stored map[string]struct {
		URLs []string `json:"urls"`
	}
	noError(t, json.Unmarshal([]byte(rawColumn(t, ctx, 1, "responsive_images")), &stored))
	for key, urls := range before.Responsive {
		var wantURLs []string
		for _, url := range urls {
			wantURLs = append(wantURLs, renamedResponsive(url, "Renamed"))
		}
		if !reflect.DeepEqual(stored[key].URLs, wantURLs) {
			t.Fatalf("responsive %s urls %v, want %v", key, stored[key].URLs, wantURLs)
		}
	}
	found, err := l.Find(ctx, 1)
	noError(t, err)
	if !reflect.DeepEqual(found.GeneratedConversions, renamed.GeneratedConversions) || !reflect.DeepEqual(found.ResponsiveImages, renamed.ResponsiveImages) {
		t.Fatalf("stored paths %+v %+v differ from returned %+v %+v", found.GeneratedConversions, found.ResponsiveImages, renamed.GeneratedConversions, renamed.ResponsiveImages)
	}
	noError(t, l.Delete(ctx, 1))
	if files := diskFiles(t, ctx, "galleries"); len(files) != 0 {
		t.Fatalf("delete after rename left %v", files)
	}
}

func TestPHPStoreRenamesMediaThatPHPRenamed(t *testing.T) {
	_, after := loadPHPRename(t)
	client := phpApplication(t, phpFixture{Rows: []map[string]any{after.Row}})
	ctx := client.Context()
	l := ml.From(ctx)
	for _, file := range after.Files {
		noError(t, storage.Use("galleries").Put(ctx, file, []byte(file)))
	}
	m, err := l.Find(ctx, 1)
	noError(t, err)
	paths := []string{m.OriginalPath}
	for _, p := range m.GeneratedConversions {
		paths = append(paths, p)
	}
	for _, images := range m.ResponsiveImages {
		for _, image := range images {
			paths = append(paths, image.Path)
		}
	}
	slices.Sort(paths)
	if !reflect.DeepEqual(paths, after.Files) {
		t.Fatalf("paths read from the PHP row %v, PHP files %v", paths, after.Files)
	}
	_, err = l.Rename(ctx, 1, "Again.PNG")
	noError(t, err)
	var want []string
	for _, file := range after.Files {
		want = append(want, renamedResponsive(strings.Replace(file, "Renamed", "Again", 1), "Again"))
	}
	slices.Sort(want)
	if got := diskFiles(t, ctx, "galleries"); !reflect.DeepEqual(got, want) {
		t.Fatalf("files after rename:\n%v\nwant:\n%v", got, want)
	}
}

func TestPHPStoreRegeneratesResponsiveImagesAfterPHPRename(t *testing.T) {
	_, after := loadPHPRename(t)
	client := phpApplication(t, phpFixture{Rows: []map[string]any{after.Row}})
	ctx := client.Context()
	l := ml.From(ctx)
	for _, file := range after.Files {
		noError(t, storage.Use("galleries").Put(ctx, file, []byte(file)))
	}
	neighbor := "1/responsive-images/another___thumb_320_160.PNG"
	noError(t, storage.Use("galleries").Put(ctx, neighbor, []byte("neighbor")))
	for _, name := range []string{"", "thumb"} {
		noError(t, l.GenerateResponsive(ctx, 1, name))
	}
	m, err := l.Find(ctx, 1)
	noError(t, err)
	want := []string{m.OriginalPath, m.GeneratedConversions["thumb"], m.GeneratedConversions["banner"], neighbor}
	for _, name := range []string{"", "thumb"} {
		if len(m.ResponsiveImages[name]) != 2 {
			t.Fatalf("responsive images for %q: %+v", name, m.ResponsiveImages[name])
		}
		for _, image := range m.ResponsiveImages[name] {
			if !strings.HasPrefix(path.Base(image.Path), "Renamed___") {
				t.Fatalf("regeneration retained old filename %s", image.Path)
			}
			want = append(want, image.Path)
		}
	}
	slices.Sort(want)
	if got := diskFiles(t, ctx, "galleries"); !reflect.DeepEqual(got, want) {
		t.Fatalf("regeneration left untracked files:\n%v\nwant:\n%v", got, want)
	}
	noError(t, l.Delete(ctx, 1))
	if got := diskFiles(t, ctx, "galleries"); !reflect.DeepEqual(got, []string{neighbor}) {
		t.Fatalf("delete left media files or removed a neighbor: %v", got)
	}
}

func TestPHPStoreFileLifecycleWithSeparateDisks(t *testing.T) {
	requireMagick(t)
	client := phpApplication(t, phpFixture{}, func(c *ml.Config) {
		c.Processor = ml.NewDefaultProcessor()
		c.ConversionsDisk = "brands"
		c.Prefix = "shared"
		c.Widths = func(int64, int, int) []int { return []int{40, 20} }
		c.Profiles[galleryType] = ml.StaticProfile{MediaConversions: []ml.Conversion{
			{Name: "thumb", KeepOriginalFormat: true, Width: 40, Height: 20, Fit: "stretch", NonOptimized: true, Responsive: true},
		}}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	m, err := ml.AddMediaFromStream(ctx, &Gallery{ID: 7}, "Photo.PNG", bytes.NewReader(raster(t))).ToMediaCollection(ctx, "files")
	noError(t, err)
	noError(t, l.GenerateResponsive(ctx, m.ID, ""))
	oldOriginal := m.OriginalPath
	oldFiles := diskFiles(t, ctx, "brands")
	if len(oldFiles) != 5 {
		t.Fatalf("expected a conversion and four responsive images: %v", oldFiles)
	}
	_, err = l.Rename(ctx, m.ID, "Renamed.PNG")
	noError(t, err)
	m, err = l.Find(ctx, m.ID)
	noError(t, err)
	if path.Base(m.GeneratedConversions["thumb"]) != "Renamed-thumb.PNG" {
		t.Fatalf("conversion path after reload: %s", m.GeneratedConversions["thumb"])
	}
	for _, old := range oldFiles {
		if exists, err := storage.Use("brands").Exists(ctx, old); err != nil || exists {
			t.Fatalf("old derivative survived rename: %s %v", old, err)
		}
		data, err := storage.Use("brands").Get(ctx, strings.Replace(old, "Photo", "Renamed", 1))
		noError(t, err)
		if !bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")) {
			t.Fatalf("renamed derivative is not PNG: %s", old)
		}
	}
	if exists, err := storage.Use("galleries").Exists(ctx, oldOriginal); err != nil || exists {
		t.Fatalf("old original survived rename: %v %v", exists, err)
	}
	for _, name := range []string{"", "thumb"} {
		url, err := l.URL(ctx, m, name)
		noError(t, err)
		srcset, err := l.Srcset(ctx, m, name)
		noError(t, err)
		if !strings.Contains(url, "Renamed") || strings.Contains(srcset, "Photo") || !strings.Contains(srcset, "Renamed___") {
			t.Fatalf("stale URLs after rename: %s %s", url, srcset)
		}
	}
	copied, err := l.Copy(ctx, m.ID, ml.Owner{Type: galleryType, ID: "8"}, "files", "galleries")
	noError(t, err)
	moved, err := l.Move(ctx, m.ID, ml.Owner{Type: galleryType, ID: "9"}, "files", "galleries")
	noError(t, err)
	if _, err := l.Find(ctx, m.ID); !db.IsNotFound(err) {
		t.Fatalf("move retained old row: %v", err)
	}
	for _, item := range []ml.Media{copied, moved} {
		data, err := storage.Use(item.Disk).Get(ctx, item.OriginalPath)
		noError(t, err)
		if !bytes.Equal(data, raster(t)) {
			t.Fatal("copy or move changed original bytes")
		}
		data, err = storage.Use(item.ConversionsDisk).Get(ctx, item.GeneratedConversions["thumb"])
		noError(t, err)
		info, err := png.DecodeConfig(bytes.NewReader(data))
		noError(t, err)
		if info.Width != 40 || info.Height != 20 {
			t.Fatalf("copy or move did not regenerate the conversion: %+v", info)
		}
		noError(t, l.Delete(ctx, item.ID))
	}
	for _, disk := range []string{"galleries", "brands"} {
		if files := diskFiles(t, ctx, disk); len(files) != 0 {
			t.Fatalf("lifecycle left files on %s: %v", disk, files)
		}
	}
}
