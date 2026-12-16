package medialibrary_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	ml "github.com/spatie/laravel-medialibrary-go"
	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queuetest"
	"go.laravel.com/storage"
)

func TestCopyWithConversionsReusesFilesAndDoesNotQueueCopiedWork(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.Processor = variantProcessor{}
		c.Widths = func(int64, int, int) []int { return []int{96, 48} }
		c.Profiles["article"] = ml.StaticProfile{
			MediaCollections: []ml.Collection{{Name: "images", Responsive: true}},
			MediaConversions: []ml.Conversion{{Name: "thumb", Responsive: true}, {Name: "preview", Format: "png"}},
		}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	source, err := l.AddMediaFromString(ml.Owner{Type: "article", ID: "source"}, "original").UsingFileName("photo.jpg").ToMediaCollection(ctx, "images")
	noError(t, err)
	for name, p := range source.GeneratedConversions {
		noError(t, storage.Use(source.ConversionsDisk).Put(ctx, p, []byte("copied "+name)))
	}
	for name, images := range source.ResponsiveImages {
		for i, image := range images {
			noError(t, storage.Use(source.ConversionsDisk).Put(ctx, image.Path, []byte(fmt.Sprintf("copied %s %d", name, i))))
		}
	}
	queued := queuetest.New(client)
	copy, err := l.CopyWithConversions(ctx, source.ID, ml.Owner{Type: "article", ID: "target"}, "images", "")
	noError(t, err)
	queued.AssertNothingPushed()
	if copy.ID == source.ID || copy.UUID == source.UUID || len(copy.GeneratedConversions) != 2 || !reflect.DeepEqual(copy.Placeholders, source.Placeholders) {
		t.Fatalf("copy lost metadata: %+v", copy)
	}
	for name, p := range copy.GeneratedConversions {
		client.Disk(copy.ConversionsDisk).AssertContents(p, "copied "+name)
	}
	for name, images := range source.ResponsiveImages {
		if len(copy.ResponsiveImages[name]) != len(images) {
			t.Fatalf("missing responsive group %q: %+v", name, copy.ResponsiveImages)
		}
		for i, image := range copy.ResponsiveImages[name] {
			if image.Path == images[i].Path || image.Width != images[i].Width || image.Height != images[i].Height {
				t.Fatalf("responsive copy points at source: %+v", image)
			}
			client.Disk(copy.ConversionsDisk).AssertContents(image.Path, fmt.Sprintf("copied %s %d", name, i))
		}
	}

	ordinary, err := l.Copy(ctx, source.ID, ml.Owner{Type: "article", ID: "ordinary"}, "images", "")
	noError(t, err)
	if ordinary.HasGeneratedConversion("thumb") {
		t.Fatal("ordinary copy did not use the normal queue")
	}
	queued.AssertPushedTimes[ml.PerformConversions](1)
	queued.AssertPushedTimes[ml.GenerateResponsiveImages](1)

	delete(source.GeneratedConversions, "preview")
	noError(t, l.Save(ctx, &source))
	_, err = l.CopyWithConversions(ctx, source.ID, ml.Owner{Type: "article", ID: "partial"}, "images", "")
	noError(t, err)
	pushed := queued.Pushed[ml.PerformConversions]()
	if len(pushed) != 2 || !reflect.DeepEqual(pushed[1].Job.Names, []string{"preview"}) {
		t.Fatalf("copy queued already-copied conversions: %+v", pushed)
	}
	queued.AssertPushedTimes[ml.GenerateResponsiveImages](1)
}

func TestCopyWithConversionsFallbacks(t *testing.T) {
	for _, scenario := range []string{"missing file", "not generated", "new conversion", "new format", "changed dimensions", "different disk", "missing responsive", "partial responsive", "partial original responsive", "legacy disk", "separate derivatives", "unrequested responsive"} {
		t.Run(scenario, func(t *testing.T) {
			profile := ml.StaticProfile{MediaConversions: []ml.Conversion{{Name: "thumb", Format: "jpg"}, {Name: "other", Format: "png"}}}
			target := profile
			target.MediaConversions = append([]ml.Conversion(nil), profile.MediaConversions...)
			if strings.Contains(scenario, "responsive") || scenario == "separate derivatives" {
				profile.MediaConversions[0].Responsive = true
				target.MediaConversions[0].Responsive = scenario != "unrequested responsive"
			}
			if scenario == "partial original responsive" {
				profile.MediaCollections = []ml.Collection{{Name: "images", Responsive: true}}
				target.MediaCollections = profile.MediaCollections
			}
			if scenario == "new format" {
				target.MediaConversions[0].Format = "webp"
			}
			if scenario == "changed dimensions" {
				target.MediaConversions[0].Width = 50
			}
			if scenario == "new conversion" {
				profile.MediaConversions = profile.MediaConversions[1:]
			}
			store := ml.NewModelStore(func(m *ml.Media) *ml.Media { return m })
			client := application(t, func(c *ml.Config) {
				c.Processor = variantProcessor{}
				c.QueueConversions = false
				c.Store = store
				c.Widths = func(int64, int, int) []int { return []int{96, 48} }
				c.Profiles["source"] = profile
				c.Profiles["target"] = target
				if scenario == "separate derivatives" {
					c.ConversionsDisk = "derived"
				}
			})
			ctx := client.Context()
			l := ml.From(ctx)
			source, err := l.AddMediaFromString(ml.Owner{Type: "source", ID: "1"}, "original").UsingFileName("photo.jpg").ToMediaCollection(ctx, "images")
			noError(t, err)
			if p := source.GeneratedConversions["thumb"]; p != "" {
				noError(t, storage.Use(source.ConversionsDisk).Put(ctx, p, []byte("already generated")))
			}
			noError(t, storage.Use(source.ConversionsDisk).Put(ctx, source.GeneratedConversions["other"], []byte("other reused")))
			disk := ""
			switch scenario {
			case "missing file":
				noError(t, storage.Use(source.ConversionsDisk).Delete(ctx, source.GeneratedConversions["thumb"]))
			case "not generated":
				delete(source.GeneratedConversions, "thumb")
				noError(t, store.Save(ctx, &source))
			case "missing responsive":
				delete(source.ResponsiveImages, "thumb")
				noError(t, store.Save(ctx, &source))
			case "partial responsive":
				noError(t, storage.Use(source.ConversionsDisk).Delete(ctx, source.ResponsiveImages["thumb"][1].Path))
			case "partial original responsive":
				noError(t, storage.Use(source.ConversionsDisk).Delete(ctx, source.ResponsiveImages[""][1].Path))
			case "legacy disk":
				source.ConversionsDisk = ""
				noError(t, store.Save(ctx, &source))
			case "different disk", "separate derivatives":
				disk = "derived"
			}
			copy, err := l.CopyWithConversions(ctx, source.ID, ml.Owner{Type: "target", ID: "2"}, "images", disk, func(a *ml.FileAdder) {
				if scenario == "partial responsive" {
					a.UsingFileName("renamed.jpg")
				}
			})
			noError(t, err)
			data, err := storage.Use(copy.ConversionsDisk).Get(ctx, copy.GeneratedConversions["thumb"])
			noError(t, err)
			reused := scenario == "legacy disk" || scenario == "separate derivatives" || scenario == "unrequested responsive" || scenario == "changed dimensions" || scenario == "partial original responsive"
			if (string(data) == "already generated") != reused {
				t.Fatalf("thumb %q, reused=%v", data, reused)
			}
			if scenario == "new format" && path.Ext(copy.GeneratedConversions["thumb"]) != ".webp" {
				t.Fatalf("wrong format: %+v", copy)
			}
			other, err := storage.Use(copy.ConversionsDisk).Get(ctx, copy.GeneratedConversions["other"])
			noError(t, err)
			if (string(other) == "other reused") != (scenario != "different disk") {
				t.Fatalf("unaffected conversion: %q", other)
			}
			if scenario == "unrequested responsive" && (len(copy.ResponsiveImages) != 0 || len(copy.Placeholders) != 0) {
				t.Fatalf("copied unrequested responsive images: %+v", copy)
			}
			if scenario == "partial original responsive" && len(copy.ResponsiveImages[""]) != 2 {
				t.Fatalf("original responsive fallback missing: %+v", copy)
			}
			if scenario == "partial responsive" {
				oldName := path.Base(source.ResponsiveImages["thumb"][0].Path)
				oldDestination := path.Join(path.Dir(copy.ResponsiveImages["thumb"][0].Path), oldName)
				client.Disk("public").AssertMissing(oldDestination)
			}
			if scenario == "partial responsive" || scenario == "missing responsive" || scenario == "separate derivatives" {
				if len(copy.ResponsiveImages["thumb"]) != 2 {
					t.Fatalf("responsive fallback missing: %+v", copy)
				}
				for _, image := range copy.ResponsiveImages["thumb"] {
					_, err := storage.Use(copy.ConversionsDisk).Get(ctx, image.Path)
					noError(t, err)
				}
			}
		})
	}
}

func TestCopyWithConversionsFromLegacyPHPRows(t *testing.T) {
	for _, legacy := range []any{nil, ""} {
		t.Run(fmt.Sprintf("disk=%v", legacy), func(t *testing.T) {
			client := phpApplication(t, phpFixture{}, func(c *ml.Config) {
				c.Processor = variantProcessor{}
				c.Widths = func(int64, int, int) []int { return []int{96, 48} }
				c.Profiles[galleryType] = ml.StaticProfile{MediaConversions: []ml.Conversion{{Name: "thumb", Responsive: true}}}
			})
			ctx := client.Context()
			l := ml.From(ctx)
			owner := ml.Owner{Type: galleryType, ID: "1"}
			source, err := l.AddMediaFromString(owner, "original").UsingFileName("photo.jpg").ToMediaCollection(ctx, "photos")
			noError(t, err)
			noError(t, storage.Use(source.Disk).Put(ctx, source.GeneratedConversions["thumb"], []byte("PHP conversion")))
			_, err = db.Table("media").WhereEq("id", source.ID).Update(ctx, db.Values{"conversions_disk": legacy})
			noError(t, err)
			copy, err := l.CopyWithConversions(ctx, source.ID, owner, "photos", "", func(a *ml.FileAdder) { a.UsingFileName("renamed.jpg") })
			noError(t, err)
			client.Disk("galleries").AssertContents(copy.GeneratedConversions["thumb"], "PHP conversion")
			var generated map[string]bool
			noError(t, json.Unmarshal([]byte(rawColumn(t, ctx, copy.ID, "generated_conversions")), &generated))
			if len(copy.ResponsiveImages["thumb"]) != 2 || !generated["thumb"] {
				t.Fatalf("PHP metadata did not survive reload: %+v", copy)
			}
			noError(t, l.Delete(ctx, copy.ID))
			client.Disk("galleries").AssertContents(source.GeneratedConversions["thumb"], "PHP conversion")
			for _, image := range source.ResponsiveImages["thumb"] {
				client.Disk("galleries").AssertExists(image.Path)
			}
		})
	}
}

func TestDeletingRenamedCopyPreservesSourceDerivatives(t *testing.T) {
	client := application(t, func(c *ml.Config) {
		c.Processor = conversionProcessor{}
		c.Widths = func(int64, int, int) []int { return []int{96} }
		c.Profiles["article"] = ml.StaticProfile{
			MediaCollections: []ml.Collection{{Name: "images", Responsive: true}},
			MediaConversions: []ml.Conversion{{Name: "thumb", Responsive: true}},
		}
	})
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "1"}
	source, err := l.AddMediaFromString(owner, "original").UsingFileName("photo.jpg").ToMediaCollection(ctx, "images")
	noError(t, err)
	copy, err := l.CopyWithConversions(ctx, source.ID, owner, "images", "", func(a *ml.FileAdder) { a.UsingFileName("renamed.jpg") })
	noError(t, err)
	if path.Base(copy.GeneratedConversions["thumb"]) != "renamed-thumb.jpg" || len(copy.ResponsiveImages[""]) != 1 || !strings.HasPrefix(path.Base(copy.ResponsiveImages[""][0].Path), "renamed___") {
		t.Fatalf("renamed copy: %+v", copy)
	}
	noError(t, l.Delete(ctx, copy.ID))
	client.Disk("public").AssertExists(source.OriginalPath).AssertExists(source.GeneratedConversions["thumb"])
	client.Disk("public").AssertMissing(copy.OriginalPath).AssertMissing(copy.GeneratedConversions["thumb"])
	for name, images := range source.ResponsiveImages {
		for _, image := range images {
			client.Disk("public").AssertExists(image.Path)
		}
		for _, image := range copy.ResponsiveImages[name] {
			client.Disk("public").AssertMissing(image.Path)
		}
	}
}

func TestCopyWithConversionsOnS3(t *testing.T) {
	var mu sync.Mutex
	objects := map[string][]byte{}
	copies := map[string]string{}
	var failedSource string
	arrived := make(chan struct{}, 2)
	release := make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := r.URL.Path
		if from := r.Header.Get("X-Amz-Copy-Source"); from != "" {
			decoded, err := url.PathUnescape(from)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			copies[key] = from
			data, exists := objects[decoded]
			fail := decoded == failedSource
			mu.Unlock()
			if r.Header.Get("X-Amz-Acl") != "" {
				t.Error("copy must leave visibility to the bucket policy")
			}
			select {
			case arrived <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				return
			}
			if fail || !exists {
				http.Error(w, "<Error><Code>NoSuchKey</Code></Error>", http.StatusNotFound)
				return
			}
			mu.Lock()
			objects[key] = append([]byte(nil), data...)
			mu.Unlock()
			io.WriteString(w, "<CopyObjectResult><ETag>copied</ETag></CopyObjectResult>")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			objects[key], _ = io.ReadAll(r.Body)
		case http.MethodDelete:
			delete(objects, key)
		case http.MethodHead, http.MethodGet:
			data, exists := objects[key]
			if !exists {
				http.Error(w, "<Error><Code>NoSuchKey</Code></Error>", http.StatusNotFound)
				return
			}
			if r.Method == http.MethodGet && strings.Contains(key, "/conversions/") {
				t.Error("conversion bytes downloaded instead of copied server-side")
			}
			w.Header().Set("Content-Length", strconv.Itoa(len(data)))
			if r.Method == http.MethodGet {
				w.Write(data)
			}
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	t.Cleanup(server.Close)
	client := laraveltest.New(t, laravel.Options{
		Drivers: []db.Driver{sqlite.Driver},
		Configure: func(c *config.Config, _ *config.Env) {
			c.Database.URL = "sqlite::memory:"
			c.Filesystems.Disks["objects"] = config.S3Disk{Bucket: "media", Region: "us-east-1", Endpoint: server.URL, PathStyle: true,
				Credentials: config.AWSCredentials{AccessKeyID: "test", SecretAccessKey: "test"}}
		},
		Packages: []laravel.Package{ml.New(func(c *ml.Config) {
			c.Disk = "objects"
			c.Prefix = "library-root"
			c.QueueConversions = false
			c.Processor = conversionProcessor{}
			c.Profiles["article"] = ml.StaticProfile{MediaConversions: []ml.Conversion{{Name: "thumb"}, {Name: "other"}, {Name: "failed"}}}
		})},
	}, laraveltest.RefreshDatabase, laraveltest.Queue("sync"))
	ctx := client.Context()
	l := ml.From(ctx)
	owner := ml.Owner{Type: "article", ID: "1"}
	source, err := l.AddMediaFromString(owner, "original").UsingFileName("photo #20%.jpg").SanitizingFileName(func(name string) (string, error) { return name, nil }).ToMediaCollection(ctx, "images")
	noError(t, err)
	for name, p := range source.GeneratedConversions {
		noError(t, storage.Use("objects").Put(ctx, p, []byte("copied "+name)))
	}
	mu.Lock()
	failedSource = "/media/" + source.GeneratedConversions["failed"]
	mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	go func() {
		for range 2 {
			select {
			case <-arrived:
			case <-ctx.Done():
				return
			}
		}
		unblock()
	}()
	copy, err := l.CopyWithConversions(ctx, source.ID, owner, "images", "", func(a *ml.FileAdder) { a.UsingFileName("copy #25%.jpg") })
	noError(t, err)
	mu.Lock()
	defer mu.Unlock()
	if len(copies) != 3 || len(copy.GeneratedConversions) != 3 {
		t.Fatalf("server-side copies: %+v", copies)
	}
	for name, p := range copy.GeneratedConversions {
		key := "/media/" + p
		want := "copied " + name
		if name == "failed" {
			want = "failed:0:original"
		}
		if string(objects[key]) != want {
			t.Errorf("%s: %q, want %q", name, objects[key], want)
		}
		from := source.GeneratedConversions[name]
		wantSource := "/media/" + path.Dir(from) + "/" + url.PathEscape(path.Base(from))
		if copies[key] != wantSource {
			t.Errorf("copy source %q, want %q", copies[key], wantSource)
		}
	}
}
