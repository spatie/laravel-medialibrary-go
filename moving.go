package medialibrary

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"sync"

	"go.laravel.com/db"
	"go.laravel.com/storage"
)

// Copy associates a fresh original with another owner, retaining metadata and regenerating its conversions.
func (l *Library) Copy(ctx context.Context, id int64, owner Owner, collection, disk string, configure ...func(*FileAdder)) (Media, error) {
	return l.copy(ctx, id, owner, collection, disk, false, configure...)
}

// CopyWithConversions copies matching generated derivatives and generates only those that cannot be copied.
// Callers must define equivalent conversions. Only names and output formats are compared.
func (l *Library) CopyWithConversions(ctx context.Context, id int64, owner Owner, collection, disk string, configure ...func(*FileAdder)) (Media, error) {
	return l.copy(ctx, id, owner, collection, disk, true, configure...)
}

func (l *Library) copy(ctx context.Context, id int64, owner Owner, collection, disk string, conversions bool, configure ...func(*FileAdder)) (Media, error) {
	m, err := l.Find(ctx, id)
	if err != nil {
		return Media{}, err
	}
	adder := l.AddMediaFromDisk(owner, m.OriginalPath, m.Disk).PreservingOriginal().UsingFileName(m.FileName).UsingName(m.Name).WithCustomProperties(m.CustomProperties).WithManipulations(m.Manipulations)
	if conversions {
		adder.copyConversionsFrom = &m
	}
	for _, change := range configure {
		change(adder)
	}
	return adder.ToMediaCollection(ctx, collection, disk)
}

func (l *Library) copyConversions(ctx context.Context, source Media, m *Media, responsive bool) (err error) {
	disk := source.ConversionsDisk
	if disk == "" {
		disk = source.Disk
	}
	if disk != m.ConversionsDisk {
		return nil
	}
	type group struct {
		name       string
		conversion string
		images     []ResponsiveImage
		files      []fileMove
	}
	sourceConversions := l.conversions(source)
	var groups []group
	for _, c := range l.conversions(*m) {
		from := source.GeneratedConversions[c.Name]
		if !c.applies(m.CollectionName) || from == "" || !slices.ContainsFunc(sourceConversions, func(sc Conversion) bool { return sc.Name == c.Name }) {
			continue
		}
		to, err := l.conversionPath(*m, c.Name)
		if err != nil {
			return err
		}
		if path.Ext(from) != path.Ext(to) {
			continue
		}
		images, exists := source.ResponsiveImages[c.Name]
		if c.Responsive && !exists {
			continue
		}
		g := group{name: c.Name, conversion: to, files: []fileMove{{disk, from, to}}}
		if c.Responsive {
			g.images = slices.Clone(images)
		}
		groups = append(groups, g)
	}
	if images, exists := source.ResponsiveImages[""]; responsive && source.FileName == m.FileName && exists {
		groups = append(groups, group{images: slices.Clone(images)})
	}
	var files []fileMove
	for i := range groups {
		g := &groups[i]
		for j, image := range g.images {
			to, err := l.filePath(*m, "responsive-images", path.Base(image.Path))
			if err != nil {
				return err
			}
			g.files = append(g.files, fileMove{disk, image.Path, to})
			g.images[j].Path = to
		}
		files = append(files, g.files...)
	}
	defer func() {
		if err == nil {
			return
		}
		for _, file := range files {
			if file.from != file.to {
				err = errors.Join(err, storage.Use(disk).Delete(context.WithoutCancel(ctx), file.to))
			}
		}
	}()
	failed := make([]bool, len(files))
	var workers sync.WaitGroup
	for worker := 0; worker < min(25, len(files)); worker++ {
		workers.Go(func() {
			for i := worker; i < len(files); i += 25 {
				file := files[i]
				failed[i] = storage.Use(file.disk).Copy(ctx, file.from, file.to) != nil
			}
		})
	}
	workers.Wait()
	if err := ctx.Err(); err != nil {
		return err
	}
	offset := 0
	for _, g := range groups {
		ok := !slices.Contains(failed[offset:offset+len(g.files)], true)
		offset += len(g.files)
		if !ok {
			for _, file := range g.files {
				if file.from != file.to {
					if err := storage.Use(disk).Delete(ctx, file.to); err != nil && !errors.Is(err, fs.ErrNotExist) {
						return err
					}
				}
			}
			continue
		}
		if g.conversion != "" {
			m.GeneratedConversions[g.name] = g.conversion
		}
		if g.images != nil {
			m.ResponsiveImages[g.name] = g.images
			if placeholder := source.Placeholders[g.name]; placeholder != "" {
				m.Placeholders[g.name] = placeholder
			}
		}
	}
	return l.config.Store.Save(ctx, m)
}

// Move copies successfully before deleting the old association. The new media ID may differ.
func (l *Library) Move(ctx context.Context, id int64, owner Owner, collection, disk string, configure ...func(*FileAdder)) (Media, error) {
	m, err := l.Copy(ctx, id, owner, collection, disk, configure...)
	if err != nil {
		return m, err
	}
	if err := l.Delete(ctx, id); err != nil {
		return m, err
	}
	return m, nil
}

// Rename changes the filename and moves the original, every generated conversion and every responsive image
// to the names derived from the new filename, as PHP does when file_name changes. Conversions and responsive
// images whose files are missing are skipped, like PHP skips conversions that were not generated yet.
func (l *Library) Rename(ctx context.Context, id int64, filename string) (Media, error) {
	ctx = l.context(ctx)
	m, err := l.Find(ctx, id)
	if err != nil {
		return Media{}, err
	}
	filename, err = SanitizeFileName(filename, l.config.DisallowedExtensions, l.config.AllowedExtensions)
	if err != nil {
		return Media{}, err
	}
	if filename == m.FileName {
		return m, nil
	}
	renamed, moves, err := l.renamedFiles(ctx, m, filename)
	if err != nil {
		return Media{}, err
	}
	for _, move := range moves {
		if exists, err := storage.Use(move.disk).Exists(ctx, move.to); err != nil {
			return Media{}, err
		} else if exists {
			return Media{}, fmt.Errorf("medialibrary: rename destination %s already exists", move.to)
		}
	}
	var copied []fileMove
	undo := func(err error) (Media, error) {
		cleanup := context.WithoutCancel(ctx)
		for _, move := range copied {
			err = errors.Join(err, storage.Use(move.disk).Delete(cleanup, move.to))
		}
		return Media{}, err
	}
	for _, move := range moves {
		if err := storage.Use(move.disk).Copy(ctx, move.from, move.to); err != nil {
			return undo(err)
		}
		copied = append(copied, move)
	}
	if err := l.config.Store.Save(ctx, &renamed); err != nil {
		return undo(err)
	}
	err = db.AfterCommit(ctx, func(ctx context.Context) error {
		var errs []error
		for _, move := range moves {
			if err := storage.Use(move.disk).Delete(ctx, move.from); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, err)
			}
		}
		return errors.Join(errs...)
	})
	return renamed, err
}

type fileMove struct{ disk, from, to string }

// renamedFiles returns m with filename and the paths derived from it, and the files that move with it.
func (l *Library) renamedFiles(ctx context.Context, m Media, filename string) (Media, []fileMove, error) {
	renamed := m
	renamed.FileName = filename
	var err error
	if renamed.OriginalPath, err = l.filePath(renamed, "", filename); err != nil {
		return Media{}, nil, err
	}
	if renamed.OriginalPath == m.OriginalPath {
		return Media{}, nil, fmt.Errorf("medialibrary: renamed file must have a distinct storage path")
	}
	moves := []fileMove{{m.Disk, m.OriginalPath, renamed.OriginalPath}}
	derived := func(from, to string) error {
		if from == to {
			return nil
		}
		exists, err := storage.Use(m.ConversionsDisk).Exists(ctx, from)
		if err == nil && exists {
			moves = append(moves, fileMove{m.ConversionsDisk, from, to})
		}
		return err
	}
	renamed.GeneratedConversions = maps.Clone(m.GeneratedConversions)
	for name, from := range m.GeneratedConversions {
		if from == "" {
			continue
		}
		to, err := l.conversionPath(renamed, name)
		if err != nil {
			return Media{}, nil, err
		}
		if err := derived(from, to); err != nil {
			return Media{}, nil, err
		}
		renamed.GeneratedConversions[name] = to
	}
	renamed.ResponsiveImages = maps.Clone(m.ResponsiveImages)
	for name, images := range m.ResponsiveImages {
		moved := slices.Clone(images)
		for i, image := range moved {
			base := path.Base(image.Path)
			at := strings.LastIndex(base, "___")
			if at < 0 {
				continue
			}
			to, err := l.filePath(renamed, "responsive-images", l.config.ResponsiveFileName(filename)+base[at:])
			if err != nil {
				return Media{}, nil, err
			}
			if err := derived(image.Path, to); err != nil {
				return Media{}, nil, err
			}
			moved[i].Path = to
		}
		renamed.ResponsiveImages[name] = moved
	}
	return renamed, moves, nil
}
