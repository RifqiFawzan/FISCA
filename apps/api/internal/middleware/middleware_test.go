package middleware_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"

	"github.com/fisca-app/fisca/apps/api/internal/auth"
	"github.com/fisca-app/fisca/apps/api/internal/httpx"
	"github.com/fisca-app/fisca/apps/api/internal/middleware"
)

const stubUserID = "11111111-1111-4111-8111-111111111111"

// stubVerifier menerima token "stub:<uuid>". Ia didefinisikan di file _test
// ini sehingga mustahil terkompilasi ke binary API — produksi tidak punya lagi
// token yang dipercaya apa adanya sejak ISSUE-15 menghapus AUTH_MODE=dev.
// Middleware diuji di sini dengan verifier sembarang, karena itu memang yang
// diuji middleware: meneruskan hasil verifikasi, bukan memverifikasinya.
type stubVerifier struct{}

func (stubVerifier) Mode() string { return "stub" }

func (stubVerifier) Verify(_ context.Context, raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.HasPrefix(raw, "stub:") {
		return "", auth.ErrInvalidToken
	}
	id := strings.TrimSpace(strings.TrimPrefix(raw, "stub:"))
	if _, err := uuid.Parse(id); err != nil {
		return "", auth.ErrInvalidToken
	}
	return id, nil
}

func newTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(middleware.RequestID())
	r.GET("/private", middleware.Auth(stubVerifier{}), func(c *gin.Context) {
		httpx.OK(c, gin.H{"userId": httpx.UserID(c)})
	})
	return r
}

func TestAuthRejectsMissingToken(t *testing.T) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/private", nil)

	newTestRouter().ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
	if got := w.Header().Get("X-Request-Id"); got == "" {
		t.Fatal("expected X-Request-Id header")
	}

	var body httpx.ErrorEnvelope
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Error.Code != httpx.CodeUnauthorized {
		t.Fatalf("error code = %q, want %q", body.Error.Code, httpx.CodeUnauthorized)
	}
}

func TestAuthRejectsInvalidToken(t *testing.T) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/private", nil)
	req.Header.Set("Authorization", "Bearer stub:not-a-uuid")

	newTestRouter().ServeHTTP(w, req)

	if w.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", w.Code)
	}
}

func TestAuthAttachesUserIDToContext(t *testing.T) {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/private", nil)
	req.Header.Set("Authorization", "Bearer stub:"+stubUserID)

	newTestRouter().ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body: %s)", w.Code, w.Body.String())
	}

	var body struct {
		Data struct {
			UserID string `json:"userId"`
		} `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if body.Data.UserID != stubUserID {
		t.Fatalf("userId = %q, want %q", body.Data.UserID, stubUserID)
	}
}

// render.Data (gin v1.12) sets Content-Length to the UNCOMPRESSED length right
// after WriteHeader, which gzip already processed. A stale length makes strict
// clients (undici/fetch) wait for bytes that never arrive and drop the
// connection, which broke idempotent replays end-to-end. The middleware must
// strip that header before the first compressed write.
func TestGzipDataResponseHasNoStaleContentLength(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.Gzip())
	payload := []byte(`{"data":{"message":"` + strings.Repeat("fisca ", 40) + `"}}`)
	r.GET("/replay", func(c *gin.Context) {
		c.Data(http.StatusCreated, "application/json; charset=utf-8", payload)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/replay", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", w.Code)
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if raw := w.Header().Get("Content-Length"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n != w.Body.Len() {
			t.Fatalf("Content-Length %q tidak cocok dengan body %d bytes (stale header)", raw, w.Body.Len())
		}
	}
	zr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("open gzip body: %v", err)
	}
	defer zr.Close()
	decoded, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	if !bytes.Equal(decoded, payload) {
		t.Fatalf("decoded body tidak sama dengan payload")
	}
}

func TestGzipMiddlewareCompressesJSONAndSkipsNoContent(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.Gzip())
	r.GET("/data", func(c *gin.Context) {
		httpx.OK(c, gin.H{"message": strings.Repeat("fisca ", 20)})
	})
	r.OPTIONS("/data", func(c *gin.Context) {
		c.AbortWithStatus(http.StatusNoContent)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/data", nil)
	req.Header.Set("Accept-Encoding", "gzip, deflate")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	zr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatalf("open gzip body: %v", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("read gzip body: %v", err)
	}
	if !strings.Contains(string(raw), "fisca fisca") {
		t.Fatalf("unexpected decoded payload: %s", string(raw))
	}

	wOpt := httptest.NewRecorder()
	reqOpt := httptest.NewRequest(http.MethodOptions, "/data", nil)
	reqOpt.Header.Set("Accept-Encoding", "gzip")
	r.ServeHTTP(wOpt, reqOpt)
	if wOpt.Code != http.StatusNoContent {
		t.Fatalf("OPTIONS status = %d, want 204", wOpt.Code)
	}
	if got := wOpt.Header().Get("Content-Encoding"); got != "" {
		t.Fatalf("OPTIONS Content-Encoding = %q, want empty", got)
	}
}

func TestCORSExposesExportHeaders(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(middleware.CORS([]string{"https://fisca-one.vercel.app"}))
	r.GET("/export", func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/export", nil)
	req.Header.Set("Origin", "https://fisca-one.vercel.app")
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	expose := w.Header().Get("Access-Control-Expose-Headers")
	for _, want := range []string{"Content-Disposition", "X-Export-Row-Count", "X-Request-Id"} {
		if !strings.Contains(expose, want) {
			t.Errorf("Access-Control-Expose-Headers = %q, missing %q", expose, want)
		}
	}

	wDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodGet, "/export", nil)
	reqDenied.Header.Set("Origin", "https://evil.example.com")
	r.ServeHTTP(wDenied, reqDenied)
	if got := wDenied.Header().Get("Access-Control-Expose-Headers"); got != "" {
		t.Errorf("disallowed origin got Access-Control-Expose-Headers = %q, want empty", got)
	}
}
