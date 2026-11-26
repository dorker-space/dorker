package repositories

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"dorker/internal/logger"
	"dorker/internal/models"
)

var (
	ErrEmptyLegacyProfilePath  = errors.New("legacy profile XML path cannot be empty")
	ErrInvalidLegacyProfileXML = errors.New("invalid or missing legacy profile XML block")
	ErrLegacyMaterialNotFound  = errors.New("legacy profile material not found")
)

type legacyXMLNode struct {
	name     string
	attrs    map[string]string
	children []*legacyXMLNode
	parts    []legacyXMLPart
}

type legacyXMLPart struct {
	text  string
	child *legacyXMLNode
}

// LegacyXMLProfileRepository reads the legacy profile.xml snapshot into memory.
// It exists only as a temporary compatibility bridge until prompts migrate to DB-backed
// profile and evidence storage.
type LegacyXMLProfileRepository struct {
	logger    logger.Logger
	content   string
	root      *legacyXMLNode
	materials map[string]models.Material
	order     []string
}

// NewLegacyXMLProfileRepository loads and parses the legacy XML profile file at profilePath.
func NewLegacyXMLProfileRepository(profilePath string, log logger.Logger) (*LegacyXMLProfileRepository, error) {
	if log == nil {
		return nil, ErrNilLogger
	}

	if strings.TrimSpace(profilePath) == "" {
		return nil, ErrEmptyLegacyProfilePath
	}

	data, err := os.ReadFile(profilePath)
	if err != nil {
		log.Error("read legacy profile XML failed", "error", err)

		return nil, fmt.Errorf("read legacy profile XML: %w", err)
	}

	return NewLegacyXMLProfileRepositoryFromBytes(data, log)
}

// NewLegacyXMLProfileRepositoryFromBytes parses raw legacy profile XML content into a read-only snapshot.
func NewLegacyXMLProfileRepositoryFromBytes(data []byte, log logger.Logger) (*LegacyXMLProfileRepository, error) {
	if log == nil {
		return nil, ErrNilLogger
	}

	docRoot, err := parseLegacyXMLDocument(data)
	if err != nil {
		log.Error("parse legacy profile XML failed", "error", err)

		return nil, err
	}

	if findLegacyTag(docRoot, "profile") == nil {
		return nil, fmt.Errorf("%w: profile", ErrInvalidLegacyProfileXML)
	}

	repo := &LegacyXMLProfileRepository{
		logger:  log,
		content: string(data),
		root:    docRoot,
	}

	if err := repo.collectMaterials(); err != nil {
		log.Error("index legacy profile materials failed", "error", err)

		return nil, err
	}

	return repo, nil
}

// GetCV returns the candidate core CV block from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetCV() (models.Material, error) {
	node := findLegacyTag(r.root, "cv")
	if node == nil {
		return models.Material{}, fmt.Errorf("%w: cv", ErrInvalidLegacyProfileXML)
	}

	return models.Material{ID: "profile.cv", Text: node.text()}, nil
}

// GetPreferences returns the candidate search preferences block from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetPreferences() (models.Material, error) {
	node := findLegacyTag(r.root, "search_parameters")
	if node == nil {
		return models.Material{}, fmt.Errorf("%w: search_parameters", ErrInvalidLegacyProfileXML)
	}

	return models.Material{ID: "profile.search_preferences", Text: node.text()}, nil
}

// GetSkills returns the candidate hard skills block from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetSkills() (models.Material, error) {
	node := findLegacyTag(r.root, "hard_skills")
	if node == nil {
		return models.Material{}, fmt.Errorf("%w: technologies", ErrInvalidLegacyProfileXML)
	}

	return models.Material{ID: "profile.cv.hard_skills", Text: node.text()}, nil
}

// GetEdu returns the candidate education block from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetEdu() (models.Material, error) {
	node := findLegacyTag(r.root, "education")
	if node == nil {
		return models.Material{}, fmt.Errorf("%w: education", ErrInvalidLegacyProfileXML)
	}

	return models.Material{ID: "profile.cv.education", Text: node.text()}, nil
}

// GetExperience returns all experience job blocks from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetExperience() []models.Material {
	materials, _ := r.queryBlocks("job", "company")

	return materials
}

// GetProjects returns all personal project blocks from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetProjects() []models.Material {
	materials, _ := r.queryBlocks("project", "name")

	return materials
}

// GetCoursework returns all academic course blocks from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetCoursework() []models.Material {
	materials, _ := r.queryBlocks("academic_course", "code")

	return materials
}

// GetDossier returns all dossier section blocks from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetDossier() []models.Material {
	materials, _ := r.queryBlocks("section", "question_id")

	return materials
}

// GetCoverLetterExamples returns all cover letter example blocks from the legacy XML snapshot.
func (r *LegacyXMLProfileRepository) GetCoverLetterExamples() []models.Material {
	materials, _ := r.queryBlocks("letter", "id")

	return materials
}

// GetMaterials returns a copy of all indexed selectable materials in discovery order.
func (r *LegacyXMLProfileRepository) GetMaterials() []models.Material {
	materials := make([]models.Material, 0, len(r.order))
	for _, id := range r.order {
		materials = append(materials, r.materials[id])
	}

	return materials
}

// GetMaterial looks up a single selectable material by its hierarchical XML ID.
func (r *LegacyXMLProfileRepository) GetMaterial(materialID string) (models.Material, error) {
	material, ok := r.materials[materialID]
	if !ok {
		r.logger.Debug("legacy profile material not found", "material_id", materialID)

		return models.Material{}, fmt.Errorf("%w: %s", ErrLegacyMaterialNotFound, materialID)
	}

	return material, nil
}

// FullDump returns the raw legacy XML profile document text.
func (r *LegacyXMLProfileRepository) FullDump() string {
	return r.content
}

func (r *LegacyXMLProfileRepository) collectMaterials() error {
	specs := []struct {
		tagName string
		attrKey string
	}{
		{tagName: "job", attrKey: "company"},
		{tagName: "project", attrKey: "name"},
		{tagName: "section", attrKey: "question_id"},
		{tagName: "letter", attrKey: "id"},
		{tagName: "academic_course", attrKey: "code"},
	}

	materials := make(map[string]models.Material)
	order := make([]string, 0)

	for _, spec := range specs {
		items, err := r.queryBlocks(spec.tagName, spec.attrKey)
		if err != nil {
			return err
		}

		for _, item := range items {
			if _, exists := materials[item.ID]; exists {
				return fmt.Errorf("%w: duplicate material id: %s", ErrInvalidLegacyProfileXML, item.ID)
			}

			materials[item.ID] = item
			order = append(order, item.ID)
		}
	}

	r.materials = materials
	r.order = order

	return nil
}

func (r *LegacyXMLProfileRepository) queryBlocks(tagName, attrKey string) ([]models.Material, error) {
	results := make([]models.Material, 0)

	var walk func(node *legacyXMLNode, ancestors []string) error

	walk = func(node *legacyXMLNode, ancestors []string) error {
		for _, child := range node.children {
			if child.name == tagName {
				attrValue := strings.TrimSpace(child.attrs[attrKey])
				if attrValue == "" {
					attrValue = strings.TrimSpace(child.attrs["id"])
				}

				if attrValue == "" {
					return fmt.Errorf("%w: %s missing %s", ErrInvalidLegacyProfileXML, tagName, attrKey)
				}

				parts := make([]string, 0, len(ancestors)+2)
				parts = append(parts, ancestors...)
				parts = append(parts, tagName, attrValue)

				results = append(results, models.Material{
					ID:   strings.Join(parts, "."),
					Text: child.text(),
				})
			}

			nextAncestors := append(slices.Clone(ancestors), child.name)
			if err := walk(child, nextAncestors); err != nil {
				return err
			}
		}

		return nil
	}

	if err := walk(r.root, nil); err != nil {
		return nil, err
	}

	return results, nil
}

func parseLegacyXMLDocument(data []byte) (*legacyXMLNode, error) {
	decoder := xml.NewDecoder(bytes.NewReader(data))
	// Profiles are Markdown blocks with XML-like delimiters, not XML documents.
	// Allow common loose markup without rewriting source text or
	// applying HTML nesting rules that would change hierarchical material IDs.
	decoder.Strict = false
	decoder.Entity = xml.HTMLEntity

	docRoot := &legacyXMLNode{attrs: map[string]string{}}
	stack := []*legacyXMLNode{docRoot}

	for {
		tok, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			break
		}

		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrInvalidLegacyProfileXML, err)
		}

		current := stack[len(stack)-1]

		switch token := tok.(type) {
		case xml.StartElement:
			attrs := make(map[string]string, len(token.Attr))
			for _, attr := range token.Attr {
				attrs[attr.Name.Local] = attr.Value
			}

			node := &legacyXMLNode{name: token.Name.Local, attrs: attrs}
			current.children = append(current.children, node)
			current.parts = append(current.parts, legacyXMLPart{child: node})
			stack = append(stack, node)
		case xml.EndElement:
			if len(stack) > 1 {
				stack = stack[:len(stack)-1]
			}
		case xml.CharData:
			text := string(token)
			if n := len(current.parts); n > 0 && current.parts[n-1].child == nil {
				current.parts[n-1].text += text
			} else {
				current.parts = append(current.parts, legacyXMLPart{text: text})
			}
		}
	}

	return docRoot, nil
}

func findLegacyTag(node *legacyXMLNode, name string) *legacyXMLNode {
	for _, child := range node.children {
		if child.name == name {
			return child
		}

		if found := findLegacyTag(child, name); found != nil {
			return found
		}
	}

	return nil
}

func (n *legacyXMLNode) text() string {
	lines := make([]string, 0)
	n.collectText(&lines)

	return strings.Join(lines, "\n")
}

func (n *legacyXMLNode) collectText(lines *[]string) {
	for _, part := range n.parts {
		if part.child != nil {
			part.child.collectText(lines)
			continue
		}

		trimmed := strings.TrimSpace(part.text)
		if trimmed != "" {
			*lines = append(*lines, trimmed)
		}
	}
}
