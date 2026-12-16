package medialibrary

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"time"

	laravel "go.laravel.com"
	"go.laravel.com/db"
)

// Config selects the extension points that PHP exposes through model classes and configuration.
// Configure it at startup. Profiles and strategies must be safe for concurrent requests.
type Config struct {
	Connection           string
	Disk                 string
	ConversionsDisk      string
	MaxFileSize          int64
	DisallowedExtensions []string
	AllowedExtensions    []string
	QueueConnection      string
	QueueName            string
	QueueConversions     bool
	VersionURLs          bool
	Prefix               string
	TemporaryURLLifetime time.Duration
	Store                Store
	Migrations           []db.Migration
	Profiles             map[string]Profile
	Paths                PathGenerator
	FileName             func(string, string, string) string
	ResponsiveFileName   func(string) string
	URL                  func(context.Context, Media, string) (string, error)
	RemoveFiles          func(context.Context, Media) error
	Downloader           func(context.Context, string) (io.ReadCloser, error)
	Processor            ImageProcessor
	Widths               func(int64, int, int) []int
	Placeholder          func(context.Context, []byte, ImageInfo) (string, error)
	ConversionJob        JobFactory
	ResponsiveJob        JobFactory

	// ResponsiveImageTemporaryURL signs a stored responsive image independently of URL.
	// When nil, the library uses the storage disk and accepts no signing options.
	ResponsiveImageTemporaryURL func(context.Context, Media, string, ResponsiveImage, time.Duration, map[string]string) (string, error)
}

type Package struct{ configure []func(*Config) }
type Library struct {
	config     Config
	connection string
}

func New(configure ...func(*Config)) *Package { return &Package{configure: configure} }

func DefaultConfig() Config {
	return Config{
		Disk: "public", MaxFileSize: 10 << 20, QueueConversions: true,
		TemporaryURLLifetime: 5 * time.Minute,
		DisallowedExtensions: []string{"php", "php3", "php4", "php5", "php6", "php7", "php8", "phtml", "phtm", "pht", "phps", "phar", "shtml", "shtm", "stm", "htaccess", "htpasswd", "cgi", "pl", "asp", "aspx", "jsp", "jspx"},
		Store:                NewModelStore(func(m *Media) *Media { return m }),
		Migrations: []db.Migration{
			{Name: "2026_12_02_000000_create_media_table", Run: createLegacyMediaTable},
			{Name: "2026_12_03_000000_native_media_model", Run: func(ctx context.Context) error { return UpgradeTable(ctx, "media") }},
		},
		Profiles: map[string]Profile{}, Paths: DefaultPaths{}, FileName: DefaultFileName,
		ResponsiveFileName: func(name string) string { return name[:len(name)-len(pathExtension(name))] },
		Downloader:         DownloadURL, Widths: FileSizeOptimizedWidths, Placeholder: EmbeddedPlaceholder,
		Processor:     NewDefaultProcessor(),
		ConversionJob: JobFactory{Prototype: PerformConversions{}, Make: func(p JobPayload) any { return PerformConversions{p} }},
		ResponsiveJob: JobFactory{Prototype: GenerateResponsiveImages{}, Make: func(p JobPayload) any { return GenerateResponsiveImages{p} }},
	}
}

func (p *Package) Register(app *laravel.Registrar) error {
	cfg := DefaultConfig()
	env := app.Env()
	cfg.Disk = env.String("MEDIA_DISK", cfg.Disk)
	cfg.ConversionsDisk = env.String("MEDIA_CONVERSIONS_DISK", "")
	cfg.MaxFileSize = int64(env.Int("MEDIA_MAX_FILE_SIZE", int(cfg.MaxFileSize)))
	cfg.QueueConnection = env.String("MEDIA_QUEUE_CONNECTION", "")
	cfg.QueueName = env.String("MEDIA_QUEUE", "")
	cfg.QueueConversions = env.Bool("QUEUE_CONVERSIONS_BY_DEFAULT", true)
	cfg.VersionURLs = env.Bool("MEDIA_VERSION_URLS", false)
	cfg.Prefix = env.String("MEDIA_PREFIX", "")
	for _, change := range p.configure {
		change(&cfg)
	}
	if cfg.Disk == "" || cfg.MaxFileSize < 1 || cfg.MaxFileSize == int64(^uint64(0)>>1) || cfg.Store == nil || cfg.Paths == nil || cfg.FileName == nil || cfg.ResponsiveFileName == nil || cfg.Widths == nil || cfg.Downloader == nil {
		return fmt.Errorf("medialibrary: disk, positive maximum size and strategies are required")
	}
	if cfg.ConversionJob.Make == nil || cfg.ResponsiveJob.Make == nil {
		return fmt.Errorf("medialibrary: job factories are required")
	}
	for kind, profile := range cfg.Profiles {
		if kind == "" || profile == nil {
			return fmt.Errorf("medialibrary: invalid profile %q", kind)
		}
	}
	library := &Library{config: cfg, connection: cfg.Connection}
	if store, ok := cfg.Store.(interface{ bind(*Library) }); ok {
		store.bind(library)
	}
	app.Services(library)
	app.Migrations(cfg.Migrations...)
	app.Jobs(cfg.ConversionJob.Prototype, cfg.ResponsiveJob.Prototype)
	app.Commands(&maintenanceCommand{operation: "clear"}, &maintenanceCommand{operation: "clean"}, &maintenanceCommand{operation: "regenerate"})
	imageViews, err := fs.Sub(views, "views")
	if err != nil {
		return err
	}
	app.Views("media-library", imageViews)
	return nil
}

func From(ctx context.Context) *Library { return laravel.ServicesOf[*Library](ctx) }

// OnConnection returns an independent handle selecting a named Laravel database connection.
// Queued jobs retain this name. Use this rather than only changing the request's database context.
func (l *Library) OnConnection(name string) *Library {
	copy := *l
	copy.connection = name
	return &copy
}

func (l *Library) context(ctx context.Context) context.Context {
	if l.connection == "" {
		return ctx
	}
	return db.From(db.Connection(ctx, l.connection)).Within(ctx).Context(ctx)
}

func (l *Library) collection(owner Owner, name string) Collection {
	if p := l.config.Profiles[owner.Type]; p != nil {
		for _, c := range p.Collections(owner) {
			if c.Name == name {
				return c
			}
		}
	}
	return Collection{Name: name}
}

func (l *Library) conversions(m Media) []Conversion {
	var all []Conversion
	if p := l.config.Profiles[m.OwnerType]; p != nil {
		all = append(all, p.Conversions(m)...)
	}
	if c := l.collection(m.Identity(), m.CollectionName); c.Conversions != nil {
		all = append(all, c.Conversions(m)...)
	}
	return all
}

var _ laravel.Package = (*Package)(nil)
