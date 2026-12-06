package proxy

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

type redownRequest struct {
	URL string `json:"url"`
}

func (h *ProxyHandler) handleRedown(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	if h.config.ArchiveProxyURL == "" || h.config.ArchiveProxyToken == "" {
		writeJSONError(w, http.StatusServiceUnavailable, "archive proxy is not configured")
		return
	}
	baseURL, err := url.Parse(h.config.ArchiveProxyURL)
	if err != nil || (baseURL.Scheme != "http" && baseURL.Scheme != "https") || baseURL.Host == "" || baseURL.User != nil {
		writeJSONError(w, http.StatusServiceUnavailable, "invalid archive proxy configuration")
		return
	}

	bodyBytes, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, "failed to read request body")
		return
	}

	rawURL, err := extractRedownURL(r.Header.Get("Content-Type"), bodyBytes)
	if err != nil || rawURL == "" {
		writeJSONError(w, http.StatusBadRequest, "missing download url")
		return
	}

	host, decodedPath, escapedPath, query, err := parseRedownArchiveURL(rawURL)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	ttl := time.Duration(h.config.ArchiveProxySignTTL) * time.Second
	if ttl <= 0 {
		ttl = time.Hour
	}
	canonical := canonicalArchiveTarget(host, decodedPath, query)
	sig, err := signArchiveTarget(h.config.ArchiveProxyToken, canonical, time.Now().Add(ttl))
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "failed to sign archive url")
		return
	}

	signedURL := h.config.ArchiveProxyURL + "/hath/" + host + escapedPath
	if encoded := query.Encode(); encoded != "" {
		signedURL += "?" + encoded + "&sign=" + sig
	} else {
		signedURL += "?sign=" + sig
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]string{"url": signedURL})
}

func extractRedownURL(contentType string, body []byte) (string, error) {
	ct := strings.ToLower(contentType)
	if strings.HasPrefix(ct, "application/x-www-form-urlencoded") {
		vals, err := url.ParseQuery(string(body))
		if err != nil {
			return "", err
		}
		return strings.TrimSpace(vals.Get("url")), nil
	}
	var req redownRequest
	if err := json.Unmarshal(body, &req); err != nil {
		return "", err
	}
	return strings.TrimSpace(req.URL), nil
}

func parseRedownArchiveURL(rawURL string) (host, decodedPath, escapedPath string, query url.Values, err error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || u.Host == "" {
		return "", "", "", nil, errors.New("invalid archive url")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", "", "", nil, errors.New("invalid archive url scheme")
	}

	if u.Scheme == "https" && validHathHost(u.Host) {
		host = strings.ToLower(u.Host)
		decodedPath = u.Path
		escapedPath = u.EscapedPath()
	} else if strings.HasPrefix(u.Path, "/hath/") {
		hathHost, decodedRest, ok := strings.Cut(strings.TrimPrefix(u.Path, "/hath/"), "/")
		_, escapedRest, escapedOK := strings.Cut(strings.TrimPrefix(u.EscapedPath(), "/hath/"), "/")
		if !ok || !escapedOK || !validHathHost(hathHost) {
			return "", "", "", nil, errors.New("invalid hath archive url")
		}
		host = strings.ToLower(hathHost)
		decodedPath = "/" + decodedRest
		escapedPath = "/" + escapedRest
	} else {
		return "", "", "", nil, errors.New("unsupported archive host")
	}

	if !validArchivePath(decodedPath) {
		return "", "", "", nil, errors.New("invalid archive path")
	}

	query = u.Query()
	query.Del("sign")
	return host, decodedPath, escapedPath, query, nil
}

func validArchivePath(decodedPath string) bool {
	if !strings.HasPrefix(decodedPath, "/archive/") || len(decodedPath) <= len("/archive/") {
		return false
	}
	if strings.ContainsRune(decodedPath, '\\') || strings.ContainsRune(decodedPath, '\x00') {
		return false
	}
	for _, seg := range strings.Split(decodedPath, "/") {
		if seg == ".." || seg == "." {
			return false
		}
	}
	return true
}

func canonicalArchiveTarget(host, decodedPath string, query url.Values) string {
	cleaned := make(url.Values, len(query))
	for k, v := range query {
		if k == "sign" {
			continue
		}
		cp := make([]string, len(v))
		copy(cp, v)
		cleaned[k] = cp
	}
	target := "https://" + strings.ToLower(host) + decodedPath
	if encoded := cleaned.Encode(); encoded != "" {
		target += "?" + encoded
	}
	return target
}

func signArchiveTarget(token, canonicalTarget string, exp time.Time) (string, error) {
	if token == "" {
		return "", errors.New("empty archive proxy token")
	}
	key := sha256.Sum256([]byte(token))
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(rand.Reader, nonce); err != nil {
		return "", err
	}
	var plaintext [8]byte
	binary.BigEndian.PutUint64(plaintext[:], uint64(exp.Unix()))
	sealed := gcm.Seal(nonce, nonce, plaintext[:], []byte(canonicalTarget))
	return base64.RawURLEncoding.EncodeToString(sealed), nil
}

func writeJSONError(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": message})
}
