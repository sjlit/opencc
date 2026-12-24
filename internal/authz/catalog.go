// Package authz defines the single source of truth for page view and
// operation permissions. The YAML catalog is embedded and the generated Go/TS
// files are derived from it.
package authz

//go:generate go run ./gen catalog_gen.go ../../web/src/generated/authzCatalog.ts

import (
	_ "embed"
	"fmt"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

//go:embed catalog.yaml
var catalogYAML []byte

type Group struct {
	Key   string `yaml:"key" json:"key"`
	Title string `yaml:"title" json:"title"`
	Order int    `yaml:"order" json:"order"`
}

type Page struct {
	Path    string   `yaml:"path" json:"path"`
	Title   string   `yaml:"title" json:"title"`
	Group   string   `yaml:"group" json:"group"`
	Actions []string `yaml:"actions" json:"actions"`
	View    string   `yaml:"-" json:"view"`
}

type Action struct {
	Code        string   `yaml:"code" json:"code"`
	Label       string   `yaml:"label" json:"label"`
	Description string   `yaml:"description" json:"description"`
	Endpoints   []string `yaml:"endpoints" json:"endpoints"`
	Pages       []string `yaml:"-" json:"pages"`
}

type Catalog struct {
	Groups  []Group  `yaml:"groups" json:"groups"`
	Pages   []Page   `yaml:"pages" json:"pages"`
	Actions []Action `yaml:"actions" json:"actions"`
}

var catalog *Catalog

func load() *Catalog {
	if catalog != nil {
		return catalog
	}
	var raw Catalog
	if err := yaml.Unmarshal(catalogYAML, &raw); err != nil {
		panic(fmt.Sprintf("parse authz catalog: %v", err))
	}
	actionByCode := make(map[string]*Action, len(raw.Actions))
	for i := range raw.Actions {
		raw.Actions[i].Code = strings.TrimSpace(raw.Actions[i].Code)
		actionByCode[raw.Actions[i].Code] = &raw.Actions[i]
	}
	pageByPath := make(map[string]*Page, len(raw.Pages))
	for i := range raw.Pages {
		p := &raw.Pages[i]
		p.Path = strings.TrimSpace(p.Path)
		p.View = ViewCode(p.Path)
		pageByPath[p.Path] = p
	}
	for i := range raw.Pages {
		page := &raw.Pages[i]
		for _, code := range page.Actions {
			if action, ok := actionByCode[code]; ok {
				action.Pages = append(action.Pages, page.Path)
			}
		}
	}
	if err := validate(&raw); err != nil {
		panic(fmt.Sprintf("invalid authz catalog: %v", err))
	}
	sort.SliceStable(raw.Groups, func(i, j int) bool { return raw.Groups[i].Order < raw.Groups[j].Order })
	sort.SliceStable(raw.Pages, func(i, j int) bool {
		return groupOrder(raw.Groups, raw.Pages[i].Group) < groupOrder(raw.Groups, raw.Pages[j].Group)
	})
	catalog = &raw
	return catalog
}

func groupOrder(groups []Group, key string) int {
	for _, g := range groups {
		if g.Key == key {
			return g.Order
		}
	}
	return 1 << 30
}

// ViewCode derives the page view permission from a canonical page path.
func ViewCode(path string) string {
	trimmed := strings.Trim(strings.TrimSpace(path), "/")
	if trimmed == "" || strings.Contains(trimmed, ":") {
		return ""
	}
	parts := strings.Split(trimmed, "/")
	parts = append(parts, "view")
	return strings.Join(parts, ".")
}

func All() *Catalog { return load() }

func Groups() []Group { return All().Groups }

func Pages() []Page { return All().Pages }

func Actions() []Action { return All().Actions }

func PageByPath(path string) (Page, bool) {
	for _, p := range All().Pages {
		if p.Path == path {
			return p, true
		}
	}
	return Page{}, false
}

// ResolvePage resolves the page resource for a concrete console path. Detail
// pages inherit the longest registered page prefix by whole segments.
func ResolvePage(path string) (Page, bool) {
	var best Page
	bestLen := 0
	for _, p := range All().Pages {
		if path == p.Path || strings.HasPrefix(path, p.Path+"/") {
			if len(p.Path) > bestLen {
				best = p
				bestLen = len(p.Path)
			}
		}
	}
	if bestLen == 0 {
		return Page{}, false
	}
	return best, true
}

func ActionCodes() []string {
	codes := make([]string, 0, len(All().Actions))
	for _, a := range All().Actions {
		codes = append(codes, a.Code)
	}
	sort.Strings(codes)
	return codes
}

func Known(code string) bool {
	for _, a := range All().Actions {
		if a.Code == code {
			return true
		}
	}
	for _, p := range All().Pages {
		if p.View == code {
			return true
		}
	}
	return false
}

func validate(c *Catalog) error {
	groupKeys := map[string]bool{}
	for _, g := range c.Groups {
		if g.Key == "" || g.Title == "" {
			return fmt.Errorf("group key and title are required")
		}
		if groupKeys[g.Key] {
			return fmt.Errorf("duplicate group %q", g.Key)
		}
		groupKeys[g.Key] = true
	}
	pagePaths := map[string]bool{}
	viewCodes := map[string]string{}
	for _, p := range c.Pages {
		if !strings.HasPrefix(p.Path, "/") || p.Path == "/" {
			return fmt.Errorf("page path must start with / and be non-root: %q", p.Path)
		}
		if pagePaths[p.Path] {
			return fmt.Errorf("duplicate page %q", p.Path)
		}
		if !groupKeys[p.Group] {
			return fmt.Errorf("page %s references unknown group %q", p.Path, p.Group)
		}
		if p.Title == "" {
			return fmt.Errorf("page %s requires a title", p.Path)
		}
		if p.View == "" {
			return fmt.Errorf("page %s has invalid view code", p.Path)
		}
		if previous, exists := viewCodes[p.View]; exists {
			return fmt.Errorf("view code %s duplicated by %s and %s", p.View, previous, p.Path)
		}
		viewCodes[p.View] = p.Path
		pagePaths[p.Path] = true
	}

	actionCodes := map[string]bool{}
	endpointOwner := map[string]string{}
	for _, a := range c.Actions {
		if a.Code == "" || a.Label == "" {
			return fmt.Errorf("action code and label are required: %+v", a)
		}
		if actionCodes[a.Code] {
			return fmt.Errorf("duplicate action %q", a.Code)
		}
		if strings.HasSuffix(a.Code, ".view") {
			return fmt.Errorf("action %q must not use the reserved .view suffix", a.Code)
		}
		if len(a.Endpoints) == 0 {
			return fmt.Errorf("action %s has no endpoint", a.Code)
		}
		for _, endpoint := range a.Endpoints {
			if endpoint == "" {
				return fmt.Errorf("action %s has an empty endpoint", a.Code)
			}
			if owner, exists := endpointOwner[endpoint]; exists && owner != a.Code {
				return fmt.Errorf("endpoint %q bound to both %s and %s", endpoint, owner, a.Code)
			}
			endpointOwner[endpoint] = a.Code
		}
		actionCodes[a.Code] = true
	}
	for _, p := range c.Pages {
		for _, code := range p.Actions {
			if !actionCodes[code] {
				return fmt.Errorf("page %s references unknown action %q", p.Path, code)
			}
		}
	}
	referenced := map[string]bool{}
	for _, a := range c.Actions {
		if len(a.Pages) == 0 {
			return fmt.Errorf("action %s is not referenced by any page", a.Code)
		}
		referenced[a.Code] = true
	}
	for _, p := range c.Pages {
		referenced[p.View] = true
	}
	if len(referenced) == 0 {
		return fmt.Errorf("empty catalog")
	}
	return nil
}

// Validate runs the catalog invariants and is called by tests.
func Validate() error {
	var raw Catalog
	if err := yaml.Unmarshal(catalogYAML, &raw); err != nil {
		return err
	}
	actionByCode := map[string]*Action{}
	for i := range raw.Actions {
		actionByCode[raw.Actions[i].Code] = &raw.Actions[i]
	}
	for i := range raw.Pages {
		raw.Pages[i].View = ViewCode(raw.Pages[i].Path)
		for _, code := range raw.Pages[i].Actions {
			if a, ok := actionByCode[code]; ok {
				a.Pages = append(a.Pages, raw.Pages[i].Path)
			}
		}
	}
	return validate(&raw)
}

// NormalizeGranted validates permission codes, deduplicates them and enforces
// the page-view dependency: an operation permission requires at least one of
// its entry pages' view permissions. When none is present, all entry page
// views are added, matching the console role editor behavior.
func NormalizeGranted(codes []string) ([]string, error) {
	knownViews := make(map[string]struct{})
	for _, p := range All().Pages {
		knownViews[p.View] = struct{}{}
	}
	actionsByCode := make(map[string]Action)
	for _, a := range All().Actions {
		actionsByCode[a.Code] = a
	}
	set := make(map[string]struct{}, len(codes))
	for _, raw := range codes {
		code := strings.TrimSpace(raw)
		if code == "" {
			continue
		}
		_, isAction := actionsByCode[code]
		_, isView := knownViews[code]
		if !isAction && !isView {
			return nil, fmt.Errorf("unknown permission code %q", code)
		}
		set[code] = struct{}{}
	}
	for code := range set {
		action, ok := actionsByCode[code]
		if !ok {
			continue
		}
		hasEntryView := false
		for _, page := range action.Pages {
			if _, ok := set[ViewCode(page)]; ok {
				hasEntryView = true
				break
			}
		}
		if !hasEntryView {
			for _, page := range action.Pages {
				set[ViewCode(page)] = struct{}{}
			}
		}
	}
	result := make([]string, 0, len(set))
	for code := range set {
		result = append(result, code)
	}
	sort.Strings(result)
	return result, nil
}

// ExpandBootstrapPermissions resolves the explicit bootstrap wildcard ("*")
// into every catalog permission. It is only used for initial seed config.
func ExpandBootstrapPermissions(codes []string) ([]string, error) {
	expanded := make([]string, 0, len(codes))
	for _, raw := range codes {
		if strings.TrimSpace(raw) == "*" {
			for _, p := range All().Pages {
				expanded = append(expanded, p.View)
			}
			for _, a := range All().Actions {
				expanded = append(expanded, a.Code)
			}
			continue
		}
		expanded = append(expanded, raw)
	}
	return NormalizeGranted(expanded)
}
