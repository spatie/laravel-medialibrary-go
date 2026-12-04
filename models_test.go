package medialibrary_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	ml "github.com/spatie/laravel-medialibrary-go"
	laravel "go.laravel.com"
	"go.laravel.com/db"
	"go.laravel.com/db/sqlite"
	"go.laravel.com/laraveltest"
	"go.laravel.com/model"
	"go.laravel.com/schema"
)

type Article struct {
	ID    int64      `json:"id"`
	Slug  string     `json:"slug"`
	Media []ml.Media `json:"media,omitzero" model:"morph_many,name=owner"`
}

func (Article) MorphName() string    { return "articles" }
func (Article) RouteKeyName() string { return "slug" }

type Clip struct {
	ID    string     `json:"id"`
	Media []ml.Media `json:"media,omitzero" model:"morph_many,name=owner"`
}

func TestNativeModelRelationships(t *testing.T) {
	client := laraveltest.New(t, laravel.Options{
		Drivers:  []db.Driver{sqlite.Driver},
		Packages: []laravel.Package{ml.New()},
		Morphs:   []any{Article{}, Clip{}},
		Migrations: []db.Migration{{Name: "owners", Run: func(ctx context.Context) error {
			if err := schema.Create(ctx, "articles", func(s *schema.Blueprint) { s.ID(); s.String("slug") }); err != nil {
				return err
			}
			return schema.Create(ctx, "clips", func(s *schema.Blueprint) { s.String("id").Primary() })
		}}},
	}, laraveltest.Env(map[string]string{"DATABASE_URL": "sqlite::memory:"}), laraveltest.RefreshDatabase, laraveltest.FakeDisk("public"))
	ctx := client.Context()
	post := Article{Slug: "not-the-primary-key"}
	noError(t, model.Create(ctx, &post))
	clip := Clip{ID: "uuid-owner"}
	noError(t, model.Create(ctx, &clip))
	attached, err := ml.AddMediaFromString(ctx, &post, "article contents").WithCustomProperties(map[string]any{"author": map[string]any{"name": "Ada"}}).ToMediaCollection(ctx, "files")
	noError(t, err)
	_, err = ml.AddMediaFromString(ctx, &clip, "clip contents").ToMediaCollection(ctx, "files")
	noError(t, err)
	noError(t, model.Load(ctx, &post, "media"))
	if len(post.Media) != 1 || post.Media[0].ID != attached.ID || post.Media[0].OwnerType != "articles" || post.Media[0].Name != "text" {
		t.Fatalf("loaded media: %+v", post.Media)
	}
	if value, ok := post.Media[0].CustomProperty("author.name"); !ok || value != "Ada" {
		t.Fatalf("native JSON column: %v, %v", value, ok)
	}
	related, err := model.Related[ml.Media](&post, "media").WhereEq("collection_name", "files").Get(ctx)
	noError(t, err)
	if len(related) != 1 || related[0].ID != attached.ID {
		t.Fatalf("related query: %+v", related)
	}
	loaded, err := model.Query[Article]().With("media").Find(ctx, post.ID)
	noError(t, err)
	if len(loaded.Media) != 1 || loaded.Media[0].ID != attached.ID {
		t.Fatalf("eager-loaded media: %+v", loaded.Media)
	}
	noError(t, model.Load(ctx, &clip, "media"))
	if len(clip.Media) != 1 || clip.Media[0].OwnerType != "clip" {
		t.Fatalf("string primary key: %+v", clip.Media)
	}
	noError(t, model.Load(ctx, &attached, "owner"))
	if owner, ok := attached.Owner.(*Article); !ok || owner.ID != post.ID {
		t.Fatalf("inverse owner: %#v", attached.Owner)
	}
	if _, err := ml.AddMediaFromString(ctx, &Article{}, "unsaved").ToMediaCollection(ctx, "files"); err == nil {
		t.Fatal("accepted an unsaved owner")
	}
	if _, err := ml.OwnerOf[Article](nil); err == nil {
		t.Fatal("accepted a nil owner")
	}
	client.AssertDatabaseCount("media", 2)
}

func TestUpgradePreservesSnapshotMetadata(t *testing.T) {
	created := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	client := application(t, func(c *ml.Config) {
		c.Migrations = append(c.Migrations, db.Migration{Name: "2026_12_02_100000_seed_legacy_media", Run: func(ctx context.Context) error {
			return db.Table("media").Insert(ctx, db.Values{
				"id": 42, "owner_type": "articles", "owner_id": "7", "collection_name": "photos",
				"order_column": 9, "revision": 3, "created_at": created, "updated_at": created,
				"data": db.NewJSON(map[string]any{
					"owner": map[string]any{"type": "articles", "id": "7"},
					"uuid":  "existing-uuid", "name": "Portrait", "file_name": "portrait.jpg", "mime_type": "image/jpeg",
					"disk": "public", "conversions_disk": "derived", "original_path": "42/portrait.jpg", "size": 1234,
					"custom_properties":     map[string]any{"author": map[string]any{"name": "Ada"}},
					"generated_conversions": map[string]string{"thumb": "42/conversions/thumb.jpg"},
					"responsive_images":     map[string][]ml.ResponsiveImage{"thumb": {{Path: "42/responsive.jpg", Width: 100, Height: 50}}},
					"placeholders":          map[string]string{"thumb": "data:image/svg+xml;base64,example"},
				}),
			})
		}})
	})
	ctx := client.Context()
	m, err := model.Find[ml.Media](ctx, 42)
	noError(t, err)
	if m.Identity() != (ml.Owner{Type: "articles", ID: "7"}) || m.UUID != "existing-uuid" || m.Name != "Portrait" || m.Size != 1234 || m.Order != 9 || m.Revision != 3 || !m.CreatedAt.Equal(created) {
		t.Fatalf("migration changed metadata: %+v", m)
	}
	if value, ok := m.CustomProperty("author.name"); !ok || value != "Ada" {
		t.Fatalf("migration lost custom properties: %v %v", value, ok)
	}
	if m.GeneratedConversions["thumb"] != "42/conversions/thumb.jpg" || !reflect.DeepEqual(m.ResponsiveImages["thumb"], []ml.ResponsiveImage{{Path: "42/responsive.jpg", Width: 100, Height: 50}}) || m.Placeholders["thumb"] == "" {
		t.Fatalf("migration lost generated files: %+v", m)
	}
	m.Name = "Updated"
	noError(t, ml.From(ctx).Save(ctx, &m))
}

func TestMetadataColumnsAcceptEmptyPHPArrays(t *testing.T) {
	client := application(t)
	ctx := client.Context()
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	noError(t, db.Table("media").Insert(ctx, db.Values{
		"id": 5, "owner_type": "article", "owner_id": "12", "collection_name": "image", "order_column": 1, "revision": 1,
		"uuid": "0b0e6a4e-7d0c-4a43-9d0b-8c1f3f4e2a10", "name": "logo", "file_name": "logo.png", "mime_type": "image/png",
		"size": 3, "disk": "public", "conversions_disk": "public", "original_path": "5/logo.png",
		"custom_properties": "[]", "manipulations": "[]", "generated_conversions": "[]", "responsive_images": "[]", "placeholders": "[]",
		"created_at": now, "updated_at": now,
	}))
	l := ml.From(ctx)
	m, err := l.Find(ctx, 5)
	noError(t, err)
	if len(m.CustomProperties) != 0 || len(m.Manipulations) != 0 || len(m.GeneratedConversions) != 0 || len(m.ResponsiveImages) != 0 || len(m.Placeholders) != 0 {
		t.Fatalf("empty arrays were not read as empty maps: %+v", m)
	}
	m.SetCustomProperty("credit", "Archive")
	noError(t, l.Save(ctx, &m))
	m, err = l.Find(ctx, 5)
	noError(t, err)
	if value, ok := m.CustomProperty("credit"); !ok || value != "Archive" {
		t.Fatalf("custom property not saved: %v %v", value, ok)
	}
	var mismatched ml.JSONMap[string]
	if err := mismatched.Scan("[1]"); err == nil {
		t.Fatal("accepted a non-empty JSON array")
	}
}
