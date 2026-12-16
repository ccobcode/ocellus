package expkit

import (
	"bytes"
	_ "crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/distribution/reference"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"github.com/ccobcode/ocellus/internal/rule"
)

const (
	defaultTimeoutSeconds = 60
	maxTimeoutSeconds     = 86400
)

// Categories 是 Expkit 规则允许声明的 OWASP Top 10:2025 漏洞分类枚举, 与 finding.Categories 对齐.
var Categories = []string{
	"broken-access-control",
	"security-misconfiguration",
	"supply-chain-failures",
	"cryptographic-failures",
	"injection",
	"insecure-design",
	"authentication-failures",
	"integrity-failures",
	"logging-alerting-failures",
	"exceptional-conditions",
	"other",
}

type Target struct {
	Type        string   `yaml:"type" json:"type"`
	Description string   `yaml:"description" json:"description"`
	Literal     string   `yaml:"literal,omitempty" json:"literal,omitempty"`
	Schemes     []string `yaml:"schemes,omitempty" json:"schemes,omitempty"`
}

func (t Target) EffectiveSchemes() []string {
	if len(t.Schemes) == 0 {
		return []string{"http", "https"}
	}
	return slices.Clone(t.Schemes)
}

type Payload struct {
	Description string         `yaml:"description" json:"description"`
	Required    bool           `yaml:"required,omitempty" json:"required,omitempty"`
	Schema      map[string]any `yaml:"schema,omitempty" json:"schema,omitempty"`
}

type Port struct {
	Name     string `yaml:"name" json:"name"`
	Protocol string `yaml:"protocol" json:"protocol"`
	Number   *int   `yaml:"port,omitempty" json:"port,omitempty"`
}

type Profile struct {
	Version     int                `yaml:"version" json:"version"`
	ID          string             `yaml:"id" json:"id"`
	Name        string             `yaml:"name" json:"name"`
	Description string             `yaml:"description" json:"description"`
	Severity    string             `yaml:"severity,omitempty" json:"severity,omitempty"`
	Category    string             `yaml:"category,omitempty" json:"category,omitempty"`
	Tags        []string           `yaml:"tags,omitempty" json:"tags,omitempty"`
	Fingerprint string             `yaml:"fingerprint,omitempty" json:"fingerprint,omitempty"`
	Image       string             `yaml:"image" json:"image"`
	Entrypoint  []string           `yaml:"entrypoint" json:"entrypoint"`
	Target      Target             `yaml:"target" json:"target"`
	Payload     *Payload           `yaml:"payload,omitempty" json:"payload,omitempty"`
	Ports       []Port             `yaml:"ports" json:"ports"`
	Timeout     int                `yaml:"timeout" json:"timeout"`
	Env         map[string]*string `yaml:"env,omitempty" json:"env,omitempty"`
}

type compiledProfile struct {
	profile            Profile
	dir                string
	builtin            bool
	customImage        bool
	fpExpr             rule.Expr
	payloadSchema      *jsonschema.Schema
	payloadExpectsJSON bool
}

var programNameRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)

//go:embed schema/profile.schema.json
var profileSchemaJSON []byte

func registerCustomFormats(c *jsonschema.Compiler) {
	c.AssertFormat()
	c.RegisterFormat(&jsonschema.Format{Name: "versioned-container-image", Validate: func(value any) error {
		name, ok := value.(string)
		if !ok {
			return nil
		}
		ref, err := reference.ParseNormalizedNamed(name)
		if err != nil {
			return err
		}
		if _, ok = ref.(reference.Digested); ok {
			return nil
		}
		if tag, ok := ref.(reference.NamedTagged); ok && tag.Tag() != "latest" {
			return nil
		}
		return fmt.Errorf("expected an explicit image version or digest")
	}})
	c.RegisterFormat(&jsonschema.Format{Name: "target-url", Validate: func(value any) error {
		if s, ok := value.(string); ok && !validURL(s, nil) {
			return fmt.Errorf("expected an absolute URL with a hostname")
		}
		return nil
	}})
	c.RegisterFormat(&jsonschema.Format{Name: "safe-url", Validate: func(value any) error {
		if s, ok := value.(string); ok && !validURL(s, []string{"http", "https"}) {
			return fmt.Errorf("expected an absolute http or https URL with a hostname")
		}
		return nil
	}})
	c.RegisterFormat(&jsonschema.Format{Name: "uri-scheme", Validate: func(value any) error {
		if s, ok := value.(string); ok && !validURL(s, nil) {
			return fmt.Errorf("expected an absolute URI with a scheme and hostname")
		}
		return nil
	}})
}

var compiledProfileSchema = sync.OnceValues(func() (*jsonschema.Schema, error) {
	const id = "urn:ocellus:expkit:profile"
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(profileSchemaJSON))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	registerCustomFormats(c)
	if err := c.AddResource(id, doc); err != nil {
		return nil, err
	}
	return c.Compile(id)
})

func compileSubSchema(id string, raw map[string]any) (*jsonschema.Schema, error) {
	b, err := json.Marshal(raw)
	if err != nil {
		return nil, err
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	c := jsonschema.NewCompiler()
	registerCustomFormats(c)
	if err := c.AddResource(id, doc); err != nil {
		return nil, err
	}
	return c.Compile(id)
}

func schemaExpectsJSON(raw map[string]any) bool {
	if raw == nil {
		return false
	}
	switch tp := raw["type"].(type) {
	case string:
		return tp != "string"
	case []any:
		hasStr := false
		for _, v := range tp {
			if s, ok := v.(string); ok && s == "string" {
				hasStr = true
				break
			}
		}
		return !hasStr && len(tp) > 0
	}
	for _, k := range []string{"properties", "required", "items", "prefixItems", "additionalProperties"} {
		if _, ok := raw[k]; ok {
			return true
		}
	}
	return false
}

func parseProfile(data []byte, dirID, dirPath, defaultImg string) (*compiledProfile, error) {
	d := yaml.NewDecoder(bytes.NewReader(data))
	var value any
	invalid := func(err error) (*compiledProfile, error) {
		return nil, fmt.Errorf("%w: %s: %v", ErrInvalid, dirID, err)
	}
	if err := d.Decode(&value); err != nil {
		return invalid(err)
	}
	if d.Decode(new(any)) != io.EOF {
		return invalid(errors.New("expected a single YAML document"))
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return invalid(err)
	}
	instance, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	if err != nil {
		return invalid(err)
	}
	schema, err := compiledProfileSchema()
	if err != nil {
		return nil, err
	}
	if err := schema.Validate(instance); err != nil {
		return invalid(err)
	}

	var wire struct {
		Version     int                `json:"version"`
		ID          string             `json:"id"`
		Name        string             `json:"name"`
		Description string             `json:"description"`
		Severity    string             `json:"severity"`
		Category    string             `json:"category"`
		Tags        []string           `json:"tags"`
		Fingerprint json.RawMessage    `json:"fingerprint"`
		Image       string             `json:"image"`
		Entrypoint  []string           `json:"entrypoint"`
		Target      Target             `json:"target"`
		Payload     *Payload           `json:"payload"`
		Ports       []Port             `json:"ports"`
		Timeout     int                `json:"timeout"`
		Env         map[string]*string `json:"env"`
	}
	wire.Timeout = defaultTimeoutSeconds
	if err := json.Unmarshal(raw, &wire); err != nil {
		return invalid(err)
	}
	if wire.ID != dirID {
		return invalid(errors.New("id must equal its directory name"))
	}

	p := Profile{
		Version:     wire.Version,
		ID:          wire.ID,
		Name:        strings.TrimSpace(wire.Name),
		Description: strings.TrimSpace(wire.Description),
		Severity:    wire.Severity,
		Category:    strings.TrimSpace(wire.Category),
		Tags:        wire.Tags,
		Image:       strings.TrimSpace(wire.Image),
		Entrypoint:  wire.Entrypoint,
		Target:      wire.Target,
		Payload:     wire.Payload,
		Ports:       wire.Ports,
		Timeout:     wire.Timeout,
		Env:         wire.Env,
	}
	if p.Ports == nil {
		p.Ports = []Port{}
	}
	customImage := p.Image != ""
	if !customImage {
		if defaultImg == "" {
			return invalid(errors.New("image is required when default image is empty"))
		}
		p.Image = defaultImg
	}
	if err := validateEntrypoint(p.Entrypoint); err != nil {
		return invalid(err)
	}
	for name := range p.Env {
		if strings.HasPrefix(name, "EXPKIT_") {
			return invalid(fmt.Errorf("env name %q uses the reserved EXPKIT_ prefix", name))
		}
	}
	names, sockets := map[string]bool{}, map[string]bool{}
	for _, port := range p.Ports {
		if names[port.Name] {
			return invalid(fmt.Errorf("duplicate port name %q", port.Name))
		}
		names[port.Name] = true
		if port.Number != nil {
			k := fmt.Sprintf("%s/%d", port.Protocol, *port.Number)
			if sockets[k] {
				return invalid(fmt.Errorf("duplicate port %s", k))
			}
			sockets[k] = true
		}
	}

	cp := &compiledProfile{
		profile:     p,
		dir:         dirPath,
		customImage: customImage,
	}

	if len(wire.Fingerprint) > 0 && string(wire.Fingerprint) != "null" {
		dsl, expr, err := parseFingerprint(wire.Fingerprint)
		if err != nil {
			return invalid(fmt.Errorf("fingerprint: %w", err))
		}
		cp.profile.Fingerprint = dsl
		cp.fpExpr = expr
	}

	if p.Payload != nil && p.Payload.Schema != nil {
		ps, err := compileSubSchema("urn:ocellus:expkit:"+p.ID+":payload", p.Payload.Schema)
		if err != nil {
			return invalid(fmt.Errorf("payload.schema: %w", err))
		}
		cp.payloadSchema = ps
		cp.payloadExpectsJSON = schemaExpectsJSON(p.Payload.Schema)
	}

	return cp, nil
}

func parseFingerprint(raw json.RawMessage) (string, rule.Expr, error) {
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		single = strings.TrimSpace(single)
		expr, err := rule.Parse(single)
		if err != nil {
			return "", nil, err
		}
		if expr == nil {
			return "", nil, errors.New("fingerprint DSL cannot be empty")
		}
		return single, expr, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err != nil {
		return "", nil, errors.New("expected a DSL string or list of DSL strings")
	}
	parts := make([]string, 0, len(list))
	for _, item := range list {
		item = strings.TrimSpace(item)
		expr, err := rule.Parse(item)
		if err != nil {
			return "", nil, err
		}
		if expr == nil {
			return "", nil, errors.New("fingerprint DSL clause cannot be empty")
		}
		if len(list) == 1 {
			parts = append(parts, item)
		} else {
			parts = append(parts, "("+item+")")
		}
	}
	combined := strings.Join(parts, " || ")
	expr, err := rule.Parse(combined)
	if err != nil {
		return "", nil, err
	}
	return combined, expr, nil
}

func validateEntrypoint(args []string) error {
	if len(args) == 1 || (len(args) == 2 && programNameRE.MatchString(args[0])) {
		script := args[len(args)-1]
		if path.Dir(script) == "/rule" && path.Clean(script) == script && programNameRE.MatchString(path.Base(script)) {
			return nil
		}
	}
	return errors.New("entrypoint must be a packaged /rule/ program or an interpreter followed by its /rule/ script")
}

func validURL(s string, schemes []string) bool {
	u, err := url.Parse(s)
	if err != nil || u.Scheme == "" || u.Hostname() == "" || strings.ContainsAny(s, " \t\n\r\\") {
		return false
	}
	if len(schemes) > 0 && !slices.Contains(schemes, u.Scheme) {
		return false
	}
	if port := u.Port(); port != "" {
		n, err := strconv.ParseUint(port, 10, 16)
		return err == nil && n > 0
	}
	return !strings.HasSuffix(u.Host, ":")
}

func decodePayloadValue(text string, expectsJSON bool) (any, error) {
	if !expectsJSON {
		return text, nil
	}
	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		return nil, errors.New("unexpected trailing JSON content")
	}
	return v, nil
}

func (cp *compiledProfile) validateCall(target string, payload *string, hasFile bool, env map[string]string) error {
	p := cp.profile
	schemes := p.Target.EffectiveSchemes()
	if !validURL(target, schemes) {
		return fmt.Errorf("%w: target must be an absolute URL with a hostname and scheme in %s", ErrInvalid, strings.Join(schemes, ", "))
	}
	if p.Target.Literal != "" && p.Target.Literal != target {
		return fmt.Errorf("%w: expected target %s", ErrInvalid, p.Target.Literal)
	}
	if payload != nil && hasFile {
		return fmt.Errorf("%w: payload and payload_file are mutually exclusive", ErrInvalid)
	}
	supplied := payload != nil || hasFile
	if supplied && p.Payload == nil {
		return fmt.Errorf("%w: rule %s does not accept a payload", ErrInvalid, p.ID)
	}
	if !supplied && p.Payload != nil && p.Payload.Required {
		return fmt.Errorf("%w: rule %s requires a payload", ErrInvalid, p.ID)
	}
	if payload != nil && cp.payloadSchema != nil {
		val, err := decodePayloadValue(*payload, cp.payloadExpectsJSON)
		if err != nil {
			return fmt.Errorf("%w: payload does not match schema: %v", ErrInvalid, err)
		}
		if err := cp.payloadSchema.Validate(val); err != nil {
			return fmt.Errorf("%w: payload does not match schema: %v", ErrInvalid, err)
		}
	}
	for name := range env {
		if _, ok := p.Env[name]; !ok {
			return fmt.Errorf("%w: env contains undeclared variable %s", ErrInvalid, name)
		}
	}
	return nil
}

func (cp *compiledProfile) resolveEnv(overrides map[string]string) (map[string]string, error) {
	if len(cp.profile.Env) == 0 {
		return nil, nil
	}
	resolved := make(map[string]string, len(cp.profile.Env))
	for name, fallback := range cp.profile.Env {
		if v, ok := overrides[name]; ok {
			resolved[name] = v
			continue
		}
		if fallback != nil {
			resolved[name] = *fallback
			continue
		}
		return nil, fmt.Errorf("%w: missing required environment variable %s", ErrInvalid, name)
	}
	return resolved, nil
}
