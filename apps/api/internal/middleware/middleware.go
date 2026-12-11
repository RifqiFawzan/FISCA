// Package middleware contains the gin middleware chain shared by every route.
package middleware

import (
	"compress/gzip"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"

	"github.com/fisca-app/fisca/apps/api/internal/auth"
	"github.com/fisca-app/fisca/apps/api/internal/httpx"
)

const requestIDHeader = "X-Request-Id"

// RequestID attaches a request id to the context and echoes it in the response.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := strings.TrimSpace(c.GetHeader(requestIDHeader))
		if id == "" || len(id) > 128 {
			id = newRequestID()
		}
		c.Set(httpx.RequestIDKey, id)
		c.Header(requestIDHeader, id)
		c.Next()
	}
}

func newRequestID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(buf)
}

// CORS allows the configured browser origins. Requests from unknown origins do
// not receive CORS headers, which makes the browser block them.
func CORS(allowedOrigins []string) gin.HandlerFunc {
	allowed := make(map[string]struct{}, len(allowedOrigins))
	for _, o := range allowedOrigins {
		allowed[strings.TrimSpace(o)] = struct{}{}
	}

	return func(c *gin.Context) {
		origin := c.GetHeader("Origin")
		if origin != "" {
			if _, ok := allowed[origin]; ok {
				c.Header("Access-Control-Allow-Origin", origin)
				c.Header("Vary", "Origin")
				c.Header("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-Id")
				c.Header("Access-Control-Allow-Methods", "GET, POST, PATCH, DELETE, OPTIONS")
				c.Header("Access-Control-Expose-Headers", "Content-Disposition, X-Export-Row-Count, X-Request-Id")
				c.Header("Access-Control-Max-Age", "7200")
			}
		}
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

// Auth requires a valid bearer token and stores the user id in the context.
func Auth(verifier auth.Verifier) gin.HandlerFunc {
	return func(c *gin.Context) {
		raw, ok := bearerToken(c.GetHeader("Authorization"))
		if !ok {
			httpx.Unauthorized(c, "missing bearer token")
			return
		}

		userID, err := verifier.Verify(c.Request.Context(), raw)
		if err != nil {
			httpx.Unauthorized(c, "invalid or expired token")
			return
		}

		c.Set(httpx.UserIDKey, userID)
		// Disimpan juga token mentahnya agar logout bisa mencabut sesi ini.
		c.Set(httpx.TokenKey, raw)
		c.Next()
	}
}

func bearerToken(header string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "bearer") {
		return "", false
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", false
	}
	return token, true
}

var gzipPool = sync.Pool{
	New: func() any {
		return gzip.NewWriter(io.Discard)
	},
}

type gzipResponseWriter struct {
	gin.ResponseWriter
	gw          *gzip.Writer
	wroteHeader bool
	bypass      bool
}

func (g *gzipResponseWriter) WriteHeader(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	if code == http.StatusNoContent || code == http.StatusNotModified || g.ResponseWriter.Header().Get("Content-Encoding") != "" {
		g.bypass = true
		g.ResponseWriter.WriteHeader(code)
		return
	}
	g.ResponseWriter.Header().Del("Content-Length")
	g.ResponseWriter.Header().Set("Content-Encoding", "gzip")
	g.ResponseWriter.Header().Add("Vary", "Accept-Encoding")
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		g.WriteHeader(http.StatusOK)
	}
	if g.bypass {
		return g.ResponseWriter.Write(p)
	}
	// Sebagian renderer (render.Data di gin v1.12) menyetel Content-Length
	// SETELAH WriteHeader, dengan panjang data TIDAK terkompresi. Bila header
	// itu lolos, klien ketat (undici/fetch) menunggu byte yang tak pernah
	// datang sampai koneksi ditutup. Header baru ter-flush pada Write pertama,
	// jadi hapus di sini sebelum kompresi menulis byte.
	g.ResponseWriter.Header().Del("Content-Length")
	if g.gw == nil {
		gw := gzipPool.Get().(*gzip.Writer)
		gw.Reset(g.ResponseWriter)
		g.gw = gw
	}
	return g.gw.Write(p)
}

func (g *gzipResponseWriter) WriteString(s string) (int, error) {
	return g.Write([]byte(s))
}

// Gzip compresses responses for clients that advertise gzip support, shrinking
// analytics and assistant JSON payloads over high-latency WAN links.
func Gzip() gin.HandlerFunc {
	return func(c *gin.Context) {
		if c.Request.Method == http.MethodHead || !strings.Contains(strings.ToLower(c.GetHeader("Accept-Encoding")), "gzip") {
			c.Next()
			return
		}
		orig := c.Writer
		gw := &gzipResponseWriter{ResponseWriter: orig}
		c.Writer = gw
		defer func() {
			if gw.gw != nil {
				_ = gw.gw.Close()
				gw.gw.Reset(io.Discard)
				gzipPool.Put(gw.gw)
			}
			c.Writer = orig
		}()
		c.Next()
	}
}
