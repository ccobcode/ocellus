package asset

import (
	"context"
	"database/sql"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ccobcode/ocellus/internal/pgdb"
	"github.com/ccobcode/ocellus/runtime/httpx"
)

type Path struct {
	ID             int64     `json:"id"`
	Key            string    `json:"key"`
	OrganizationID *int64    `json:"organization_id,omitempty"`
	Host           string    `json:"host"`
	Port           int       `json:"port"`
	Method         string    `json:"method"`
	Path           string    `json:"path"`
	Description    string    `json:"description,omitempty"`
	Remark         string    `json:"remark,omitempty"`
	CreatedAt      time.Time `json:"created_at"`
	UpdatedAt      time.Time `json:"updated_at"`
}

type PathInput struct {
	OrganizationID *int64 `json:"organization_id"`
	URL            string `json:"url"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	Method         string `json:"method"`
	Path           string `json:"path"`
	Description    string `json:"description"`
	Remark         string `json:"remark"`
}

type PathFilter struct {
	OrganizationID int64
	Host           string
	Port           int
	Method         string
	Query          string
	Limit          int
	Offset         int
	Sort           string
}

func normalizePathInput(in PathInput) (host string, port int, method, cleanPath string, err error) {
	rawHost := strings.TrimSpace(in.Host)
	rawPath := strings.TrimSpace(in.Path)
	port = in.Port

	if uRaw := strings.TrimSpace(in.URL); uRaw != "" {
		u, uerr := url.Parse(uRaw)
		if uerr != nil || u.Hostname() == "" {
			return "", 0, "", "", invalidf("invalid URL %q", in.URL)
		}
		if rawHost == "" {
			rawHost = u.Hostname()
		}
		if port == 0 {
			if pStr := u.Port(); pStr != "" {
				p, perr := strconv.Atoi(pStr)
				if perr != nil || p < 1 || p > 65535 {
					return "", 0, "", "", invalidf("invalid port in URL %q", in.URL)
				}
				port = p
			} else if strings.EqualFold(u.Scheme, "https") {
				port = 443
			} else if strings.EqualFold(u.Scheme, "http") {
				port = 80
			}
		}
		if rawPath == "" {
			rawPath = u.EscapedPath()
			if rawPath == "" {
				rawPath = "/"
			}
		}
	} else if strings.Contains(rawPath, "://") {
		u, uerr := url.Parse(rawPath)
		if uerr != nil || u.Hostname() == "" {
			return "", 0, "", "", invalidf("invalid path URL %q", in.Path)
		}
		if rawHost == "" {
			rawHost = u.Hostname()
		}
		if port == 0 {
			if pStr := u.Port(); pStr != "" {
				port, _ = strconv.Atoi(pStr)
			} else if strings.EqualFold(u.Scheme, "https") {
				port = 443
			} else if strings.EqualFold(u.Scheme, "http") {
				port = 80
			}
		}
		rawPath = u.EscapedPath()
	}

	if rawHost == "" {
		return "", 0, "", "", invalidf("host or url is required")
	}
	if addr, aerr := parseAddr(rawHost); aerr == nil {
		host = addr.String()
	} else {
		h, herr := normalizeHostname(rawHost)
		if herr != nil {
			return "", 0, "", "", herr
		}
		host = h
	}
	if port < 0 || port > 65535 {
		return "", 0, "", "", invalidf("port %d must be between 0 and 65535", port)
	}

	method = strings.ToUpper(strings.TrimSpace(in.Method))
	if method == "" {
		method = "GET"
	}
	for i := 0; i < len(method); i++ {
		c := method[i]
		if (c < 'A' || c > 'Z') && c != '-' && c != '_' {
			return "", 0, "", "", invalidf("invalid HTTP method %q", in.Method)
		}
	}

	if rawPath == "" {
		rawPath = "/"
	}
	if idx := strings.IndexAny(rawPath, "?#"); idx >= 0 {
		rawPath = rawPath[:idx]
	}
	if !strings.HasPrefix(rawPath, "/") {
		rawPath = "/" + rawPath
	}
	cleanPath = rawPath
	return host, port, method, cleanPath, nil
}

const pathCols = `id, key, organization_id, host, port, method, path, description, remark, created_at, updated_at`

func scanPath(scan func(...any) error) (Path, error) {
	var p Path
	err := scan(
		&p.ID, &p.Key, &p.OrganizationID, &p.Host, &p.Port, &p.Method, &p.Path,
		&p.Description, &p.Remark, &p.CreatedAt, &p.UpdatedAt,
	)
	return p, err
}

func (s *store) GetPath(ctx context.Context, id int64) (Path, error) {
	if id <= 0 {
		return Path{}, invalidf("invalid path id")
	}
	p, err := scanPath(s.db.QueryRowContext(ctx, `SELECT `+pathCols+` FROM paths WHERE id = $1`, id).Scan)
	if err == sql.ErrNoRows {
		return Path{}, notFoundf("path %d not found", id)
	}
	return p, err
}

func (s *store) ListPaths(ctx context.Context, f PathFilter) (httpx.Page[Path], error) {
	var w pgdb.Filter
	if f.OrganizationID > 0 {
		w.Add("organization_id = $%d", f.OrganizationID)
	}
	if h := strings.ToLower(strings.TrimSpace(f.Host)); h != "" {
		w.Add("host = $%d", h)
	}
	if f.Port > 0 {
		w.Add("port = $%d", f.Port)
	}
	if m := strings.ToUpper(strings.TrimSpace(f.Method)); m != "" && m != "ALL" {
		w.Add("method = $%d", m)
	}
	for _, tok := range strings.Fields(f.Query) {
		w.Add("(host ILIKE $%[1]d OR path ILIKE $%[1]d OR description ILIKE $%[1]d OR remark ILIKE $%[1]d)", "%"+likeEscaper.Replace(tok)+"%")
	}
	return pgdb.List(ctx, s.db, pathCols, "paths", w, pgdb.Order(f.Sort, map[string]string{"updated_at": "updated_at"}, "id"), f.Limit, f.Offset, scanPath)
}
