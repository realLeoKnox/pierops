package enrollment

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	enrollsvc "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/pkg/rpc"
	"github.com/komari-monitor/komari/web/api"
)

func TestEnrollmentStrictSingleObject(t *testing.T) {
	for _, body := range []string{`{} {}`, `{} trailing`, `null`, `[]`, `{} ]`, strings.Repeat(" ", 33000) + `{}`} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/enrollment/v1/bootstrap", strings.NewReader(body))
		var req struct {
			Token string `json:"token"`
		}
		if err := decodeStrictJSON(c, &req); err == nil {
			t.Errorf("invalid JSON accepted: %.40q", body)
		}
	}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/", strings.NewReader("{\"token\":\"fake\"} \n"))
	var req struct {
		Token string `json:"token"`
	}
	if err := decodeStrictJSON(c, &req); err != nil {
		t.Fatal(err)
	}
}
func TestEnrollmentRateBoundsAndExpiry(t *testing.T) {
	h := NewHandler(nil)
	request := func(ip string) bool {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/", nil)
		c.Request.RemoteAddr = ip + ":1234"
		release, ok := h.acquireSlotAndRate(c)
		if ok {
			release()
		}
		return ok
	}
	for i := 0; i < rateLimitMaxPerIP; i++ {
		if !request("192.0.2.1") {
			t.Fatal("early IP limit")
		}
	}
	if request("192.0.2.1") {
		t.Fatal("IP limit missing")
	}
	for i := 0; i < maxGlobalRequests; i++ {
		request(fmt.Sprintf("198.51.%d.%d", i/250, i%250+1))
	}
	if request("203.0.113.1") {
		t.Fatal("global limit missing")
	}
	h.globalWindow = time.Now().Add(-2 * time.Minute)
	for i := 0; i < maxRateBuckets; i++ {
		h.buckets[fmt.Sprintf("old-%d", i)] = []time.Time{time.Now().Add(-2 * time.Minute)}
	}
	if !request("203.0.113.2") || len(h.buckets) > maxGlobalRequests+1 {
		t.Fatal("expired buckets not cleaned")
	}
	h.buckets = map[string][]time.Time{}
	h.globalCount = 0
	for i := 0; i < maxRateBuckets; i++ {
		h.buckets[fmt.Sprintf("active-%d", i)] = []time.Time{time.Now()}
	}
	if request("203.0.113.3") {
		t.Fatal("bucket capacity bypassed")
	}
}
func TestEnrollmentBodyDeadlinePrecedesIdentityDetection(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.Use(api.IdentityMiddleware())
	engine.POST("/api/enrollment/v1/bootstrap", func(c *gin.Context) {
		if p := api.GetPrincipal(c); p == nil || p.Type != rpc.PrincipalAnonymous {
			t.Error("enrollment used legacy credential identity")
		}
		var req struct {
			Token string `json:"token"`
		}
		if err := decodeStrictJSON(c, &req); err != nil {
			c.Status(400)
			return
		}
		c.Status(200)
	})
	server := httptest.NewServer(protectIngress(engine, 100*time.Millisecond))
	defer server.Close()
	conn, err := net.Dial("tcp", strings.TrimPrefix(server.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	fmt.Fprintf(conn, "POST /api/enrollment/v1/bootstrap HTTP/1.1\r\nHost: test\r\nContent-Type: application/json\r\nContent-Length: 100\r\n\r\n{\"token\":")
	start := time.Now()
	response, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 400 || time.Since(start) > time.Second {
		t.Fatal("slow body was not bounded")
	}
	// The grant credential is never consumed by global legacy token detection.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	body := []byte(`{"token":"test-only-grant"}`)
	c.Request = httptest.NewRequest("POST", "/api/enrollment/v1/bootstrap", bytes.NewReader(body))
	if api.IdentifyPrincipal(c).Type != rpc.PrincipalAnonymous {
		t.Fatal("wrong enrollment principal")
	}
	remaining, _ := io.ReadAll(c.Request.Body)
	if !bytes.Equal(remaining, body) {
		t.Fatal("legacy identity detection read enrollment body")
	}
}

func TestEnrollmentCallerCannotChooseServerTime(t *testing.T) {
	for _, target := range []any{&enrollsvc.RedeemRequest{}, &enrollsvc.RecoverChallengeRequest{}, &enrollsvc.RecoverCompleteRequest{}} {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest("POST", "/api/enrollment/v1/redeem", strings.NewReader(`{"now":"2000-01-01T00:00:00Z"}`))
		if decodeStrictJSON(c, target) == nil {
			t.Errorf("public request accepts caller-controlled server time: %T", target)
		}
	}
}
