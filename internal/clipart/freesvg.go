// Package clipart fetches public-domain SVG drawings and stores one FreeSVG sign-in.
// The password is used once to obtain a token and is not stored.
package clipart

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/srwiley/oksvg"
	"thirdcoast.systems/rewind/internal/application"
	"thirdcoast.systems/rewind/internal/db"
	"thirdcoast.systems/rewind/pkg/encryption"
	"thirdcoast.systems/rewind/pkg/utils/crypto"
)

const (
	clipartUserAgent = "Rewind"
	defaultAPIRoot   = "https://freesvg.org"
	maxSVGBytes      = 8 << 20
	maxTokenBytes    = 16 << 10
	searchTimeout    = 20 * time.Second
	loginTimeout     = 20 * time.Second
	downloadTimeout  = 60 * time.Second
)

// ErrNotConnected means search and sticker adds need an admin sign-in.
var ErrNotConnected = errors.New("FreeSVG is not connected. Sign in on the admin clipart page.")

// ErrExpired means the saved sign-in is past the expiry stored from the token.
var ErrExpired = errors.New("FreeSVG sign-in expired. Sign in again on the admin clipart page.")

// ErrRejected means the FreeSVG API refused the saved sign-in.
var ErrRejected = errors.New("FreeSVG rejected the saved sign-in. Sign in again on the admin clipart page.")

var svgIDPattern = regexp.MustCompile(`^[0-9]{1,12}$`)

// Drawing is one FreeSVG search result. DownloadURL is the public file URL.
type Drawing struct {
	ID          string   `json:"svg_id"`
	Title       string   `json:"title,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	PreviewURL  string   `json:"preview_url,omitempty"`
	DownloadURL string   `json:"download_url"`
}

// Status is the saved sign-in an admin page may show. It has no token.
type Status struct {
	Connected     bool
	Email         string
	ExpiresAt     *time.Time
	ExpiryMissing bool
}

// ExpiresLabel is the expiry line for the admin page.
func (s Status) ExpiresLabel() string {
	if !s.Connected {
		return ""
	}
	if s.ExpiryMissing || s.ExpiresAt == nil {
		return "Expiry was not in the token."
	}
	return "Expires " + s.ExpiresAt.UTC().Format(time.RFC3339)
}

// ConnectResult is a successful sign-in after the password has been discarded.
type ConnectResult struct {
	Email         string
	ExpiresAt     *time.Time
	ExpiryMissing bool
}

// Store caches SVG files and reads the saved FreeSVG token.
type Store struct {
	db       *db.DatabaseConnection
	dir      string
	enc      *encryption.Manager
	resolved *encryption.Manager
	client   *http.Client
	apiBase  string
	now      func() time.Time
}

// NewStore caches drawings under dir/clipart/freesvg. A nil encryption manager
// is resolved from the environment when a token must be sealed or read.
// dir defaults to /exports when empty.
func NewStore(database *db.DatabaseConnection, dir string, enc *encryption.Manager) *Store {
	return &Store{db: database, dir: dir, enc: enc}
}

// ReadSVG returns a cached drawing, downloading the public file when needed.
// The request does not send the FreeSVG token.
func (s *Store) ReadSVG(ctx context.Context, source, id string) ([]byte, error) {
	if source != "freesvg" {
		return nil, errors.New("svg source must be freesvg")
	}
	path, err := s.cachePath(id)
	if err != nil {
		return nil, err
	}
	if body, err := os.ReadFile(path); err == nil && parseSVG(body) == nil {
		return body, nil
	}
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	body, code, err := s.do(ctx, http.MethodGet, s.apiRoot()+"/download/"+id, "", nil)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, errors.New("FreeSVG drawing was not found")
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("FreeSVG download failed (%d)", code)
	}
	if err = parseSVG(body); err != nil {
		return nil, err
	}
	if err = writeCache(path, body); err != nil {
		return nil, err
	}
	return body, nil
}

// Prepare requires a usable sign-in, then downloads and parses the drawing
// before a thumbnail draft changes.
func (s *Store) Prepare(ctx context.Context, source, id string) error {
	if strings.TrimSpace(source) == "" {
		source = "freesvg"
	}
	if source != "freesvg" {
		return errors.New("svg source must be freesvg")
	}
	if _, err := s.usableToken(ctx); err != nil {
		return err
	}
	_, err := s.ReadSVG(ctx, source, id)
	return err
}

// Search lists FreeSVG drawings. An empty query lists the recent feed.
// page 0 means the first page. The maximum page is 100.
func (s *Store) Search(ctx context.Context, query string, page int) ([]Drawing, error) {
	query, err := cleanQuery(query)
	if err != nil {
		return nil, err
	}
	page, err = normalizePage(page)
	if err != nil {
		return nil, err
	}
	bearer, err := s.usableToken(ctx)
	if err != nil {
		return nil, err
	}
	return s.search(ctx, bearer, query, page)
}

// Status reports the saved email and expiry without decrypting the token.
func (s *Store) Status(ctx context.Context) (Status, error) {
	row, err := s.row(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Status{}, nil
		}
		return Status{}, err
	}
	st := Status{Connected: true, Email: row.Email, ExpiryMissing: !row.TokenExpiresAt.Valid}
	if row.TokenExpiresAt.Valid {
		t := row.TokenExpiresAt.Time.UTC()
		st.ExpiresAt = &t
	}
	return st, nil
}

// Connect exchanges the password for a token, encrypts that token, and drops the password.
func (s *Store) Connect(ctx context.Context, email, password string) (ConnectResult, error) {
	email = strings.TrimSpace(email)
	if email == "" || password == "" || len(email) > 320 || len(password) > 1024 || !strings.Contains(email, "@") || strings.ContainsAny(email, " \r\n") {
		return ConnectResult{}, errors.New("Enter a FreeSVG email and sign-in")
	}
	signed, err := s.login(ctx, email, password)
	if err != nil {
		return ConnectResult{}, err
	}
	if err = s.save(ctx, email, signed.token, signed.expires); err != nil {
		return ConnectResult{}, err
	}
	return ConnectResult{Email: email, ExpiresAt: signed.expires, ExpiryMissing: signed.missing}, nil
}

// Disconnect removes the saved sign-in.
func (s *Store) Disconnect(ctx context.Context) error {
	q, err := s.queries(ctx)
	if err != nil {
		return err
	}
	return q.DeleteFreeSVGAccount(ctx)
}

type signIn struct {
	token   string
	expires *time.Time
	missing bool
}

// login calls the FreeSVG login API. The result token is sealed and then discarded.
func (s *Store) login(ctx context.Context, email, password string) (signIn, error) {
	payload, err := json.Marshal(map[string]string{"email": email, "password": password})
	if err != nil {
		return signIn{}, errors.New("FreeSVG sign-in failed")
	}
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	body, code, err := s.do(ctx, http.MethodPost, s.apiRoot()+"/api/v1/auth/login", "", payload)
	if err != nil {
		return signIn{}, errors.New("FreeSVG sign-in failed")
	}
	if code < 200 || code >= 300 {
		return signIn{}, signInFailure(code, body, password)
	}
	token, err := loginToken(body)
	if err != nil {
		return signIn{}, err
	}
	if strings.Contains(token, password) {
		return signIn{}, errors.New("FreeSVG sign-in returned an unusable token")
	}
	exp, ok := tokenExpiry(token)
	return signIn{token: token, expires: exp, missing: !ok}, nil
}

func (s *Store) search(ctx context.Context, bearer, query string, page int) ([]Drawing, error) {
	endpoint := s.apiRoot() + "/api/v1/svgs?page=" + strconv.Itoa(page)
	if query != "" {
		endpoint = s.apiRoot() + "/api/v1/search?query=" + url.QueryEscape(query) + "&page=" + strconv.Itoa(page)
	}
	ctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	body, code, err := s.do(ctx, http.MethodGet, endpoint, bearer, nil)
	if err != nil {
		return nil, errors.New("FreeSVG search failed")
	}
	if code == http.StatusUnauthorized || code == http.StatusForbidden {
		return nil, ErrRejected
	}
	if code < 200 || code >= 300 {
		return nil, fmt.Errorf("FreeSVG search failed (%d)", code)
	}
	return ParseDrawings(body, s.apiRoot())
}

func (s *Store) save(ctx context.Context, email, token string, expires *time.Time) error {
	sealed, err := s.seal(token)
	if err != nil {
		return err
	}
	q, err := s.queries(ctx)
	if err != nil {
		return err
	}
	params := &db.UpsertFreeSVGAccountParams{Email: email, Token: sealed}
	if expires != nil {
		params.TokenExpiresAt = pgtype.Timestamptz{Time: expires.UTC(), Valid: true}
	}
	if err = q.UpsertFreeSVGAccount(ctx, params); err != nil {
		return errors.New("FreeSVG sign-in could not be stored")
	}
	return nil
}

func (s *Store) usableToken(ctx context.Context) (string, error) {
	row, err := s.row(ctx)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return "", ErrNotConnected
		}
		return "", err
	}
	var expires *time.Time
	if row.TokenExpiresAt.Valid {
		t := row.TokenExpiresAt.Time
		expires = &t
	}
	if err = tokenStillValid(expires, s.clock()); err != nil {
		return "", err
	}
	mgr, err := s.manager()
	if err != nil {
		return "", errors.New("FreeSVG sign-in cannot be read. Sign in again on the admin clipart page.")
	}
	token := row.Token
	plain, err := encryption.DecryptValue(mgr, &token)
	if err != nil || strings.TrimSpace(plain) == "" {
		return "", errors.New("FreeSVG sign-in cannot be read. Sign in again on the admin clipart page.")
	}
	return plain, nil
}

func (s *Store) seal(token string) (crypto.EncryptedString, error) {
	mgr, err := s.manager()
	if err != nil {
		return crypto.EncryptedString{}, errors.New("FreeSVG sign-in could not be stored")
	}
	return encryption.Encrypt(mgr, token)
}

func (s *Store) manager() (*encryption.Manager, error) {
	if s != nil && s.enc != nil {
		return s.enc, nil
	}
	if s != nil && s.resolved != nil {
		return s.resolved, nil
	}
	mgr, err := application.InitEncryptionManager()
	if err != nil {
		return nil, err
	}
	if s != nil {
		s.resolved = mgr
	}
	return mgr, nil
}

func (s *Store) queries(ctx context.Context) (*db.Queries, error) {
	if s == nil || s.db == nil {
		return nil, errors.New("clipart store is unavailable")
	}
	return s.db.Queries(ctx), nil
}

func (s *Store) row(ctx context.Context) (*db.GetFreeSVGAccountRow, error) {
	q, err := s.queries(ctx)
	if err != nil {
		return nil, err
	}
	return q.GetFreeSVGAccount(ctx)
}

func (s *Store) apiRoot() string {
	if s != nil && strings.TrimSpace(s.apiBase) != "" {
		return strings.TrimRight(s.apiBase, "/")
	}
	return defaultAPIRoot
}

func (s *Store) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now()
	}
	return time.Now()
}

func (s *Store) cachePath(id string) (string, error) {
	if !svgIDPattern.MatchString(id) {
		return "", errors.New("svg id must be digits")
	}
	root := "/exports"
	if s != nil && strings.TrimSpace(s.dir) != "" {
		root = s.dir
	}
	dir := filepath.Join(root, "clipart", "freesvg")
	path := filepath.Join(dir, id+".svg")
	rel, err := filepath.Rel(dir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("svg id must be digits")
	}
	return path, nil
}

func (s *Store) httpClient() *http.Client {
	if s != nil && s.client != nil {
		return s.client
	}
	return defaultClipartClient
}

var defaultClipartClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after redirects")
		}
		if len(via) > 0 && req.URL.Host != via[0].URL.Host {
			req.Header.Del("Authorization")
		}
		return nil
	},
}

// do performs one FreeSVG request. bearer is omitted on the public download path.
func (s *Store) do(ctx context.Context, method, rawURL, bearer string, body []byte) ([]byte, int, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, reader)
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("User-Agent", clipartUserAgent)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if bearer != "" && !strings.Contains(req.URL.Path, "/download/") {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := s.httpClient().Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	buf, err := io.ReadAll(io.LimitReader(resp.Body, maxSVGBytes+1))
	if err != nil {
		return nil, resp.StatusCode, err
	}
	if len(buf) > maxSVGBytes {
		return nil, resp.StatusCode, errors.New("FreeSVG response is too large")
	}
	return buf, resp.StatusCode, nil
}

func signInFailure(status int, body []byte, password string) error {
	if password != "" && bytes.Contains(body, []byte(password)) {
		body = bytes.ReplaceAll(body, []byte(password), nil)
	}
	_ = body
	if status == http.StatusUnauthorized || status == http.StatusForbidden {
		return errors.New("FreeSVG rejected that sign-in")
	}
	return fmt.Errorf("FreeSVG sign-in failed (%d)", status)
}

func loginToken(body []byte) (string, error) {
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return "", errors.New("FreeSVG sign-in returned an unreadable response")
	}
	token := findToken(raw, 0)
	if token == "" || len(token) > maxTokenBytes || strings.ContainsAny(token, "\r\n") {
		return "", errors.New("FreeSVG sign-in did not return a token")
	}
	return token, nil
}

func findToken(v any, depth int) string {
	obj, ok := v.(map[string]any)
	if !ok || depth > 3 {
		return ""
	}
	if s, ok := obj["token"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s)
	}
	for _, key := range []string{"data", "result", "auth"} {
		if nested, ok := obj[key]; ok {
			if s := findToken(nested, depth+1); s != "" {
				return s
			}
		}
	}
	return ""
}

func tokenExpiry(token string) (*time.Time, bool) {
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return nil, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		payload, err = base64.URLEncoding.DecodeString(parts[1])
		if err != nil {
			return nil, false
		}
	}
	var claims map[string]any
	if err = json.Unmarshal(payload, &claims); err != nil {
		return nil, false
	}
	raw, ok := claims["exp"]
	if !ok || raw == nil {
		return nil, false
	}
	var unix int64
	switch n := raw.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) || n <= 0 || n != math.Trunc(n) {
			return nil, false
		}
		unix = int64(n)
	default:
		return nil, false
	}
	t := time.Unix(unix, 0).UTC()
	return &t, true
}

func tokenStillValid(expires *time.Time, now time.Time) error {
	if expires == nil {
		return nil
	}
	if !expires.After(now) {
		return ErrExpired
	}
	return nil
}

func cleanQuery(q string) (string, error) {
	q = strings.TrimSpace(q)
	if len([]rune(q)) > 200 {
		return "", errors.New("query is too long")
	}
	for _, r := range q {
		if r < 0x20 {
			return "", errors.New("query has a control character")
		}
	}
	return q, nil
}

func normalizePage(page int) (int, error) {
	if page == 0 {
		page = 1
	}
	if page < 1 || page > 100 {
		return 0, errors.New("page must be from 1 to 100")
	}
	return page, nil
}

// ParseDrawings accepts the undocumented FreeSVG list shapes.
// downloadRoot is the public site origin used to build download URLs.
func ParseDrawings(body []byte, downloadRoot string) ([]Drawing, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, errors.New("FreeSVG returned an empty response")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	var raw any
	if err := dec.Decode(&raw); err != nil {
		return nil, errors.New("FreeSVG returned an unreadable response")
	}
	list, ok := drawingList(raw)
	if !ok {
		return nil, errors.New("FreeSVG returned an unexpected response")
	}
	root := strings.TrimRight(downloadRoot, "/")
	if root == "" {
		root = defaultAPIRoot
	}
	out := make([]Drawing, 0, len(list))
	for _, item := range list {
		obj, ok := item.(map[string]any)
		if !ok {
			continue
		}
		id, ok := digitID(first(obj, "id", "svg_id", "svgId"))
		if !ok {
			continue
		}
		title := clipRunes(stringField(first(obj, "title", "name", "description")), 300)
		drawing := Drawing{
			ID:          id,
			Title:       title,
			Tags:        clipTags(obj["tags"]),
			PreviewURL:  safeHTTPURL(stringField(first(obj, "preview_url", "preview", "image", "thumbnail", "img"))),
			DownloadURL: root + "/download/" + id,
		}
		out = append(out, drawing)
		if len(out) == 50 {
			break
		}
	}
	return out, nil
}

func drawingList(raw any) ([]any, bool) {
	if list, ok := raw.([]any); ok {
		return list, true
	}
	obj, ok := raw.(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range []string{"data", "svgs", "results", "items", "records"} {
		if list, ok := obj[key].([]any); ok {
			return list, true
		}
	}
	inner, ok := obj["data"].(map[string]any)
	if !ok {
		return nil, false
	}
	for _, key := range []string{"svgs", "results", "items", "records", "data"} {
		if list, ok := inner[key].([]any); ok {
			return list, true
		}
	}
	return nil, false
}

func first(obj map[string]any, keys ...string) any {
	for _, key := range keys {
		if v, ok := obj[key]; ok && v != nil {
			return v
		}
	}
	return nil
}

func digitID(v any) (string, bool) {
	var s string
	switch t := v.(type) {
	case string:
		s = strings.TrimSpace(t)
	case json.Number:
		s = t.String()
	case float64:
		if t <= 0 || t > 999999999999 || t != math.Trunc(t) {
			return "", false
		}
		s = strconv.FormatInt(int64(t), 10)
	default:
		return "", false
	}
	if !svgIDPattern.MatchString(s) {
		return "", false
	}
	return s, true
}

func stringField(v any) string {
	s, _ := v.(string)
	return strings.TrimSpace(s)
}

func clipTags(v any) []string {
	var parts []string
	switch t := v.(type) {
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			}
		}
	case string:
		parts = strings.Split(t, ",")
	default:
		return nil
	}
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		part = clipRunes(strings.TrimSpace(part), 64)
		if part == "" {
			continue
		}
		out = append(out, part)
		if len(out) == 20 {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func clipRunes(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func safeHTTPURL(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil {
		return ""
	}
	return u.String()
}

func parseSVG(body []byte) error {
	if len(body) == 0 || len(body) > maxSVGBytes {
		return errors.New("svg is empty or too large")
	}
	head := body
	if len(head) > 64 {
		head = head[:64]
	}
	sniff := strings.TrimSpace(strings.ToLower(string(head)))
	if strings.HasPrefix(sniff, "<!doctype html") || strings.HasPrefix(sniff, "<html") {
		return errors.New("download was not an svg")
	}
	icon, err := oksvg.ReadIconStream(bytes.NewReader(body))
	if err != nil || icon == nil || icon.ViewBox.W <= 0 || icon.ViewBox.H <= 0 {
		return errors.New("svg could not be read")
	}
	return nil
}

func writeCache(path string, body []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".svg-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	ok := false
	defer func() {
		if !ok {
			_ = os.Remove(tmpName)
		}
	}()
	if _, err = tmp.Write(body); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Chmod(0o644); err != nil {
		_ = tmp.Close()
		return err
	}
	if err = tmp.Close(); err != nil {
		return err
	}
	_ = os.Remove(path)
	if err = os.Rename(tmpName, path); err != nil {
		return err
	}
	ok = true
	return nil
}
