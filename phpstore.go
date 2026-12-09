package medialibrary

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.laravel.com/date"
	"go.laravel.com/db"
)

const phpOriginalImages = "media_library_original"

var errUnboundPHPStore = errors.New("medialibrary: register the PHPStore as Config.Store before using it")

// PHPStore persists media in the table created by spatie/laravel-medialibrary for PHP, so a Go application
// can share media rows and files with a PHP application. Paths, generated conversions and responsive images
// are derived from the row the way PHP derives them, and columns a save does not change keep PHP's JSON.
// Use one PHPStore for one package registration.
type PHPStore struct {
	table   string
	library *Library
}

// NewPHPStore reads and writes the named PHP media table, usually "media".
func NewPHPStore(table string) *PHPStore { return &PHPStore{table: table} }

func (s *PHPStore) bind(l *Library) { s.library = l }

type phpRow struct {
	ID                   int64      `db:"id"`
	ModelType            string     `db:"model_type"`
	ModelID              string     `db:"model_id"`
	UUID                 *string    `db:"uuid"`
	CollectionName       string     `db:"collection_name"`
	Name                 string     `db:"name"`
	FileName             string     `db:"file_name"`
	MIMEType             *string    `db:"mime_type"`
	Disk                 string     `db:"disk"`
	ConversionsDisk      *string    `db:"conversions_disk"`
	Size                 int64      `db:"size"`
	Manipulations        string     `db:"manipulations"`
	CustomProperties     string     `db:"custom_properties"`
	GeneratedConversions string     `db:"generated_conversions"`
	ResponsiveImages     string     `db:"responsive_images"`
	OrderColumn          *int64     `db:"order_column"`
	CreatedAt            *time.Time `db:"created_at"`
	UpdatedAt            *time.Time `db:"updated_at"`
}

// revision fingerprints the stored columns. PHP has no revision column, so any write by either
// application changes it and stale saves are still rejected with ErrConflict.
func (r phpRow) revision() int64 {
	h := fnv.New64a()
	for _, part := range []string{r.ModelType, r.ModelID, nullable(r.UUID), r.CollectionName, r.Name, r.FileName,
		nullable(r.MIMEType), r.Disk, nullable(r.ConversionsDisk), strconv.FormatInt(r.Size, 10), r.Manipulations,
		r.CustomProperties, r.GeneratedConversions, r.ResponsiveImages, nullable(r.OrderColumn)} {
		h.Write([]byte(part))
		h.Write([]byte{0})
	}
	return int64(h.Sum64() >> 1)
}

func nullable[T any](value *T) string {
	if value == nil {
		return "\x01"
	}
	return fmt.Sprint(*value)
}

func valueOf[T any](value *T) T {
	var zero T
	if value == nil {
		return zero
	}
	return *value
}

func (s *PHPStore) Find(ctx context.Context, id int64) (Media, error) {
	var row phpRow
	if err := db.Table(s.table).FindInto(ctx, &row, id); err != nil {
		return Media{}, err
	}
	return s.media(row)
}

func (s *PHPStore) List(ctx context.Context, owner Owner, collection string) ([]Media, error) {
	q := db.Table(s.table).WhereEq("model_type", owner.Type).WhereEq("model_id", owner.ID)
	if collection != "*" {
		q = q.WhereEq("collection_name", collection)
	}
	var rows []phpRow
	if err := q.OrderBy("order_column").OrderBy("id").GetInto(ctx, &rows); err != nil {
		return nil, err
	}
	return s.all(rows)
}

func (s *PHPStore) Page(ctx context.Context, after int64, limit int) ([]Media, error) {
	var rows []phpRow
	if err := db.Table(s.table).WhereGt("id", after).OrderBy("id").Limit(limit).GetInto(ctx, &rows); err != nil {
		return nil, err
	}
	return s.all(rows)
}

func (s *PHPStore) Insert(ctx context.Context, m *Media) error {
	values, err := phpColumns(*m)
	if err != nil {
		return err
	}
	if m.UUID == "" {
		values["uuid"] = nil
	}
	now := date.Now(ctx).Truncate(time.Second)
	values["created_at"], values["updated_at"] = now, now
	id, err := db.Table(s.table).InsertGetID(ctx, values)
	if err != nil {
		return err
	}
	saved, err := s.Find(ctx, id)
	if err != nil {
		return err
	}
	*m = saved
	return nil
}

// Save writes only the columns whose values changed, so JSON that Go does not model survives.
func (s *PHPStore) Save(ctx context.Context, m *Media) error {
	var saved Media
	err := db.Transaction(ctx, func(ctx context.Context) error {
		current, err := s.lock(ctx, *m)
		if err != nil {
			return err
		}
		previous, err := phpColumns(current)
		if err != nil {
			return err
		}
		next, err := phpColumns(*m)
		if err != nil {
			return err
		}
		changes := db.Values{}
		for column, value := range next {
			if fmt.Sprint(value) != fmt.Sprint(previous[column]) {
				changes[column] = value
			}
		}
		if len(changes) == 0 {
			saved = current
			return nil
		}
		changes["updated_at"] = date.Now(ctx).Truncate(time.Second)
		if _, err := db.Table(s.table).WhereEq("id", m.ID).Update(ctx, changes); err != nil {
			return err
		}
		saved, err = s.Find(ctx, m.ID)
		return err
	})
	if err == nil {
		*m = saved
	}
	return err
}

func (s *PHPStore) Delete(ctx context.Context, m Media) error {
	return db.Transaction(ctx, func(ctx context.Context) error {
		if _, err := s.lock(ctx, m); err != nil {
			return err
		}
		_, err := db.Table(s.table).WhereEq("id", m.ID).Delete(ctx)
		return err
	})
}

func (s *PHPStore) lock(ctx context.Context, m Media) (Media, error) {
	var row phpRow
	if err := db.Table(s.table).LockForUpdate().FindInto(ctx, &row, m.ID); err != nil {
		return Media{}, err
	}
	if row.revision() != m.Revision {
		return Media{}, ErrConflict
	}
	return s.media(row)
}

func (s *PHPStore) all(rows []phpRow) ([]Media, error) {
	items := make([]Media, 0, len(rows))
	for _, row := range rows {
		m, err := s.media(row)
		if err != nil {
			return nil, err
		}
		items = append(items, m)
	}
	return items, nil
}

type phpResponsiveImages struct {
	URLs      []string `json:"urls"`
	Base64SVG string   `json:"base64svg,omitempty"`
}

func (s *PHPStore) media(row phpRow) (Media, error) {
	if s.library == nil {
		return Media{}, errUnboundPHPStore
	}
	l := s.library
	m := Media{ID: row.ID, UUID: valueOf(row.UUID), OwnerType: row.ModelType, OwnerID: row.ModelID, CollectionName: row.CollectionName,
		Name: row.Name, FileName: row.FileName, MIMEType: valueOf(row.MIMEType), Size: row.Size, Disk: row.Disk,
		ConversionsDisk: valueOf(row.ConversionsDisk), Order: valueOf(row.OrderColumn), Revision: row.revision(),
		CreatedAt: valueOf(row.CreatedAt), UpdatedAt: valueOf(row.UpdatedAt),
		GeneratedConversions: JSONMap[string]{}, ResponsiveImages: JSONMap[[]ResponsiveImage]{}, Placeholders: JSONMap[string]{}}
	if m.ConversionsDisk == "" {
		m.ConversionsDisk = m.Disk
	}
	invalid := func(column string, err error) error {
		return fmt.Errorf("medialibrary: media %d has an unreadable %s column: %w", row.ID, column, err)
	}
	var err error
	if m.CustomProperties, err = decodePHPObject[any](row.CustomProperties); err != nil {
		return Media{}, invalid("custom_properties", err)
	}
	if m.Manipulations, err = decodePHPManipulations(row.Manipulations); err != nil {
		return Media{}, invalid("manipulations", err)
	}
	if m.OriginalPath, err = l.filePath(m, "", m.FileName); err != nil {
		return Media{}, err
	}
	generated, err := decodePHPObject[any](row.GeneratedConversions)
	if err != nil {
		return Media{}, invalid("generated_conversions", err)
	}
	for name, done := range generated {
		if done != true {
			continue
		}
		if m.GeneratedConversions[name], err = l.conversionPath(m, name); err != nil {
			return Media{}, err
		}
	}
	responsive, err := decodePHPObject[phpResponsiveImages](row.ResponsiveImages)
	if err != nil {
		return Media{}, invalid("responsive_images", err)
	}
	for key, set := range responsive {
		name := key
		if key == phpOriginalImages {
			name = ""
		}
		var images []ResponsiveImage
		for _, file := range set.URLs {
			generatedFor, width, height := parsePHPResponsiveName(file)
			if generatedFor != key {
				continue
			}
			p, err := l.filePath(m, "responsive-images", file)
			if err != nil {
				return Media{}, err
			}
			images = append(images, ResponsiveImage{Path: p, Width: width, Height: height})
		}
		if len(images) > 0 {
			m.ResponsiveImages[name] = images
		}
		if set.Base64SVG != "" {
			m.Placeholders[name] = set.Base64SVG
		}
	}
	return m, nil
}

// parsePHPResponsiveName reads "{base}___{conversion}_{width}_{height}.{extension}" as PHP's ResponsiveImage does.
func parsePHPResponsiveName(file string) (string, int, int) {
	at := strings.LastIndex(file, "___")
	if at < 0 {
		return "", 0, 0
	}
	properties, _, _ := strings.Cut(file[at+3:], ".")
	parts := strings.Split(properties, "_")
	if len(parts) < 3 {
		return "", 0, 0
	}
	width, _ := strconv.Atoi(parts[len(parts)-2])
	height, _ := strconv.Atoi(parts[len(parts)-1])
	return strings.Join(parts[:len(parts)-2], "_"), width, height
}

func phpColumns(m Media) (db.Values, error) {
	manipulations, err := encodePHPManipulations(m.Manipulations)
	if err != nil {
		return nil, err
	}
	custom, err := encodePHPObject(m.CustomProperties)
	if err != nil {
		return nil, err
	}
	done := map[string]bool{}
	for name, p := range m.GeneratedConversions {
		if p != "" {
			done[name] = true
		}
	}
	generated, err := encodePHPObject(done)
	if err != nil {
		return nil, err
	}
	sets := map[string]phpResponsiveImages{}
	key := func(name string) string {
		if name == "" {
			return phpOriginalImages
		}
		return name
	}
	for name, images := range m.ResponsiveImages {
		set := phpResponsiveImages{URLs: []string{}}
		for _, image := range images {
			set.URLs = append(set.URLs, path.Base(image.Path))
		}
		sets[key(name)] = set
	}
	for name, svg := range m.Placeholders {
		set := sets[key(name)]
		if set.URLs == nil {
			set.URLs = []string{}
		}
		set.Base64SVG = svg
		sets[key(name)] = set
	}
	responsive, err := encodePHPObject(sets)
	if err != nil {
		return nil, err
	}
	return db.Values{
		"model_type": m.OwnerType, "model_id": m.OwnerID, "uuid": m.UUID, "collection_name": m.CollectionName,
		"name": m.Name, "file_name": m.FileName, "mime_type": m.MIMEType, "disk": m.Disk,
		"conversions_disk": m.ConversionsDisk, "size": m.Size, "order_column": m.Order,
		"manipulations": manipulations, "custom_properties": custom, "generated_conversions": generated,
		"responsive_images": responsive,
	}, nil
}

// decodePHPObject reads a column written by PHP's array cast, which stores an empty array as [].
func decodePHPObject[V any](text string) (map[string]V, error) {
	values := map[string]V{}
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || trimmed == "[]" || trimmed == "null" {
		return values, nil
	}
	if err := json.Unmarshal([]byte(trimmed), &values); err != nil {
		return nil, err
	}
	return values, nil
}

func encodePHPObject[V any](values map[string]V) (string, error) {
	if len(values) == 0 {
		return "[]", nil
	}
	encoded, err := json.Marshal(values)
	return string(encoded), err
}

type phpPair struct {
	key   string
	value json.RawMessage
}

// orderedPHPObject keeps the key order of a JSON object, because PHP applies manipulations in that order.
func orderedPHPObject(raw json.RawMessage) ([]phpPair, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "[]" || string(trimmed) == "null" {
		return nil, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	if token, err := decoder.Token(); err != nil || token != json.Delim('{') {
		return nil, fmt.Errorf("expected a JSON object")
	}
	var pairs []phpPair
	for decoder.More() {
		token, err := decoder.Token()
		if err != nil {
			return nil, err
		}
		var value json.RawMessage
		if err := decoder.Decode(&value); err != nil {
			return nil, err
		}
		pairs = append(pairs, phpPair{key: token.(string), value: value})
	}
	return pairs, nil
}

var phpOperations = map[string]string{"manualCrop": "manual-crop", "focalCrop": "focal-crop", "focalCropAndResize": "focal-crop-and-resize"}

var phpParameters = map[string][]string{
	"width": {"width"}, "height": {"height"}, "resize": {"width", "height"}, "quality": {"quality"},
	"orientation": {"orientation"}, "brightness": {"brightness"}, "contrast": {"level"}, "gamma": {"gamma"},
	"blur": {"blur"}, "sharpen": {"amount"}, "pixelate": {"pixelate"}, "colorize": {"red", "green", "blue"},
	"fit": {"fit", "desiredWidth", "desiredHeight"}, "crop": {"width", "height", "position"}, "flip": {"flip"},
	"border": {"width", "type", "color"}, "manualCrop": {"width", "height", "x", "y"},
	"focalCrop": {"width", "height", "cropCenterX", "cropCenterY"}, "focalCropAndResize": {"width", "height", "cropCenterX", "cropCenterY"},
	"greyscale": {}, "sepia": {},
}

var phpCropPositions = map[string]string{"topLeft": "NorthWest", "top": "North", "topRight": "NorthEast", "left": "West",
	"center": "Center", "right": "East", "bottomLeft": "SouthWest", "bottom": "South", "bottomRight": "SouthEast"}

func decodePHPManipulations(text string) (JSONMap[[]Manipulation], error) {
	conversions, err := orderedPHPObject(json.RawMessage(text))
	if err != nil {
		return nil, err
	}
	result := JSONMap[[]Manipulation]{}
	for _, conversion := range conversions {
		operations, err := orderedPHPObject(conversion.value)
		if err != nil {
			return nil, err
		}
		list := []Manipulation{}
		for _, operation := range operations {
			m, err := decodePHPManipulation(operation.key, operation.value)
			if err != nil {
				return nil, err
			}
			list = append(list, m)
		}
		result[conversion.key] = list
	}
	return result, nil
}

// decodePHPManipulation accepts spatie/image arguments by name, as PHP stores enums, or by position.
func decodePHPManipulation(name string, raw json.RawMessage) (Manipulation, error) {
	m := Manipulation{Operation: name}
	if operation, ok := phpOperations[name]; ok {
		m.Operation = operation
	}
	parameters := phpParameters[name]
	var pairs []phpPair
	switch trimmed := bytes.TrimSpace(raw); {
	case len(trimmed) > 0 && trimmed[0] == '{':
		named, err := orderedPHPObject(trimmed)
		if err != nil {
			return m, err
		}
		slices.SortStableFunc(named, func(a, b phpPair) int {
			return position(parameters, a.key) - position(parameters, b.key)
		})
		pairs = named
	case len(trimmed) > 0 && trimmed[0] == '[':
		var values []json.RawMessage
		if err := json.Unmarshal(trimmed, &values); err != nil {
			return m, err
		}
		for i, value := range values {
			key := ""
			if i < len(parameters) {
				key = parameters[i]
			}
			pairs = append(pairs, phpPair{key: key, value: value})
		}
	default:
		pairs = []phpPair{{value: trimmed}}
	}
	for _, pair := range pairs {
		var value any
		if err := json.Unmarshal(pair.value, &value); err != nil {
			return m, err
		}
		text, isText := value.(string)
		switch {
		case pair.key == "color" && isText:
			m.Color = text
		case slices.Contains([]string{"fit", "flip", "type"}, pair.key) && isText:
			m.Mode = text
		case pair.key == "position" && isText:
			m.Mode = phpCropPositions[text]
			if m.Mode == "" {
				m.Mode = text
			}
		default:
			if number, ok := value.(float64); ok {
				m.Arguments = append(m.Arguments, number)
			} else if number, err := strconv.ParseFloat(text, 64); isText && err == nil {
				m.Arguments = append(m.Arguments, number)
			} else if isText && m.Mode == "" {
				m.Mode = text
			}
		}
	}
	return m, nil
}

func position(parameters []string, key string) int {
	if at := slices.Index(parameters, key); at >= 0 {
		return at
	}
	return len(parameters)
}

func encodePHPManipulations(manipulations map[string][]Manipulation) (string, error) {
	if len(manipulations) == 0 {
		return "[]", nil
	}
	var out bytes.Buffer
	out.WriteByte('{')
	for i, conversion := range slices.Sorted(maps.Keys(manipulations)) {
		if i > 0 {
			out.WriteByte(',')
		}
		writeJSON(&out, conversion)
		out.WriteByte(':')
		operations := manipulations[conversion]
		if len(operations) == 0 {
			out.WriteString("[]")
			continue
		}
		out.WriteByte('{')
		seen := map[string]bool{}
		for j, m := range operations {
			name, pairs := encodePHPManipulation(m)
			if seen[name] {
				return "", fmt.Errorf("medialibrary: PHP stores one %s manipulation per conversion", name)
			}
			seen[name] = true
			if j > 0 {
				out.WriteByte(',')
			}
			writeJSON(&out, name)
			out.WriteString(":{")
			for k, pair := range pairs {
				if k > 0 {
					out.WriteByte(',')
				}
				writeJSON(&out, pair.key)
				out.WriteByte(':')
				out.Write(pair.value)
			}
			out.WriteByte('}')
		}
		out.WriteByte('}')
	}
	out.WriteByte('}')
	return out.String(), nil
}

func encodePHPManipulation(m Manipulation) (string, []phpPair) {
	name := m.Operation
	for php, operation := range phpOperations {
		if operation == m.Operation {
			name = php
		}
	}
	parameters := phpParameters[name]
	value := func(v any) json.RawMessage {
		encoded, _ := json.Marshal(v)
		return encoded
	}
	or := func(text, fallback string) string {
		if text == "" {
			return fallback
		}
		return text
	}
	arguments := m.Arguments
	var pairs []phpPair
	add := func(key string, v any) { pairs = append(pairs, phpPair{key: key, value: value(v)}) }
	switch name {
	case "fit":
		add("fit", or(m.Mode, "contain"))
	case "flip":
		add("flip", or(m.Mode, "horizontal"))
	}
	offset := len(pairs)
	for i, argument := range arguments {
		key := strconv.Itoa(i)
		if at := i + offset; at < len(parameters) {
			key = parameters[at]
		}
		add(key, argument)
	}
	switch name {
	case "crop":
		mode := or(m.Mode, "Center")
		for php, gravity := range phpCropPositions {
			if gravity == mode {
				mode = php
			}
		}
		add("position", mode)
	case "border":
		add("type", or(m.Mode, "expand"))
		add("color", or(m.Color, "000000"))
	}
	return name, pairs
}

func writeJSON(out *bytes.Buffer, value string) {
	encoded, _ := json.Marshal(value)
	out.Write(encoded)
}
