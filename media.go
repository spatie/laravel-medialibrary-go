// Package medialibrary associates files, conversions and responsive images with Laravel Go models.
package medialibrary

import (
	"database/sql/driver"
	"errors"
	"strings"
	"time"

	"go.laravel.com/db"
)

var (
	ErrTooLarge   = errors.New("medialibrary: file exceeds maximum size")
	ErrFileName   = errors.New("medialibrary: filename is not allowed")
	ErrRejected   = errors.New("medialibrary: file is not accepted by collection")
	ErrConflict   = errors.New("medialibrary: media was changed by another writer")
	ErrConversion = errors.New("medialibrary: conversion does not exist")
)

// Owner identifies a saved application model. IDs may be integers or UUIDs represented as strings.
type Owner struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

// JSONMap stores an indexed map in a JSON column without hiding its values behind a wrapper.
type JSONMap[V any] map[string]V

func (m JSONMap[V]) Value() (driver.Value, error) {
	return (db.JSON[map[string]V]{V: m}).Value()
}

// Scan also accepts an empty JSON array, which PHP's json_encode writes for an empty array.
func (m *JSONMap[V]) Scan(src any) error {
	if text, ok := src.([]byte); ok {
		src = string(text)
	}
	if text, ok := src.(string); ok && strings.TrimSpace(text) == "[]" {
		*m = JSONMap[V]{}
		return nil
	}
	var value db.JSON[map[string]V]
	if err := value.Scan(src); err != nil {
		return err
	}
	*m = value.V
	return nil
}

// Media is a native Laravel model shared with processors, jobs and custom stores.
// Declare []Media on an owner with model:"morph_many,name=owner".
type Media struct {
	ID                   int64                      `json:"id"`
	UUID                 string                     `json:"uuid"`
	OwnerType            string                     `json:"owner_type"`
	OwnerID              string                     `json:"owner_id"`
	Owner                any                        `json:"owner,omitzero" model:"morph_to"`
	Connection           string                     `json:"connection"`
	CollectionName       string                     `json:"collection_name"`
	Name                 string                     `json:"name"`
	FileName             string                     `json:"file_name"`
	MIMEType             string                     `json:"mime_type"`
	Size                 int64                      `json:"size"`
	Disk                 string                     `json:"disk"`
	ConversionsDisk      string                     `json:"conversions_disk"`
	OriginalPath         string                     `json:"original_path"`
	Order                int64                      `json:"order" db:"order_column"`
	Revision             int64                      `json:"revision"`
	CustomProperties     JSONMap[any]               `json:"custom_properties"`
	Manipulations        JSONMap[[]Manipulation]    `json:"manipulations"`
	GeneratedConversions JSONMap[string]            `json:"generated_conversions"`
	ResponsiveImages     JSONMap[[]ResponsiveImage] `json:"responsive_images"`
	Placeholders         JSONMap[string]            `json:"placeholders"`
	CreatedAt            time.Time                  `json:"created_at"`
	UpdatedAt            time.Time                  `json:"updated_at"`
}

func (Media) TableName() string { return "media" }

// Identity returns the low-level owner identity used by profiles and custom stores.
func (m Media) Identity() Owner { return Owner{Type: m.OwnerType, ID: m.OwnerID} }

type ResponsiveImage struct {
	Path   string `json:"path"`
	Width  int    `json:"width"`
	Height int    `json:"height"`
}

func (m Media) HasGeneratedConversion(name string) bool { return m.GeneratedConversions[name] != "" }

// CustomProperty reads a dot-separated path. The boolean distinguishes a missing key from a stored null.
func (m Media) CustomProperty(key string) (any, bool) {
	var value any = map[string]any(m.CustomProperties)
	for _, part := range strings.Split(key, ".") {
		object, ok := value.(map[string]any)
		if !ok {
			return nil, false
		}
		value, ok = object[part]
		if !ok {
			return nil, false
		}
	}
	return value, true
}

func (m *Media) SetCustomProperty(key string, value any) {
	if m.CustomProperties == nil {
		m.CustomProperties = map[string]any{}
	}
	object := m.CustomProperties
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := object[part].(map[string]any)
		if !ok {
			next = map[string]any{}
			object[part] = next
		}
		object = next
	}
	object[parts[len(parts)-1]] = value
}

func (m *Media) ForgetCustomProperty(key string) {
	object := m.CustomProperties
	parts := strings.Split(key, ".")
	for _, part := range parts[:len(parts)-1] {
		next, ok := object[part].(map[string]any)
		if !ok {
			return
		}
		object = next
	}
	delete(object, parts[len(parts)-1])
}

// Collection defines the same collection-level policies as PHP's registerMediaCollections.
type Collection struct {
	Name             string
	Disk             string
	ConversionsDisk  string
	AcceptsMIMETypes []string
	AcceptsFile      func(Media) bool
	OnlyKeepLatest   int
	Responsive       bool
	FallbackURLs     map[string]string
	FallbackPaths    map[string]string
	Conversions      func(Media) []Conversion
}

// Profile replaces model-level collection and conversion registration. It must be safe for concurrent use.
type Profile interface {
	Collections(Owner) []Collection
	Conversions(Media) []Conversion
}

// StaticProfile is useful when every model of a type shares the same registration.
type StaticProfile struct {
	MediaCollections []Collection
	MediaConversions []Conversion
}

func (p StaticProfile) Collections(Owner) []Collection { return p.MediaCollections }
func (p StaticProfile) Conversions(Media) []Conversion { return p.MediaConversions }

type MediaAdded struct{ Media Media }
type MediaDeleted struct{ Media Media }
type CollectionCleared struct {
	Owner      Owner
	Collection string
}
type ConversionStarting struct {
	Media      Media
	Conversion string
}
type ConversionCompleted struct {
	Media      Media
	Conversion string
}
type ResponsiveImagesGenerated struct {
	Media      Media
	Conversion string
}
