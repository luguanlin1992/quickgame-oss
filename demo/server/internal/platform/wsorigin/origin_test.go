package wsorigin

import (
	"net/http/httptest"
	"testing"
)

func TestPreviewCocosEditorOrigin(t *testing.T) {
	tests := []struct {
		name, host, peer, origin string
		want                     bool
	}{
		{"本机内嵌预览", "127.0.0.1:9696", "127.0.0.1:52000", "packages://scene", true},
		{"IPv6 本机内嵌预览", "[::1]:9696", "[::1]:52000", "packages://scene", true},
		{"外部客户端伪造本机 Host", "127.0.0.1:9696", "192.0.2.1:52000", "packages://scene", false},
		{"非回环 Host", "192.0.2.2:9696", "127.0.0.1:52000", "packages://scene", false},
		{"其他编辑器来源", "127.0.0.1:9696", "127.0.0.1:52000", "packages://other", false},
		{"不透明浏览器来源", "127.0.0.1:9696", "127.0.0.1:52000", "null", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "http://"+tt.host+"/ws", nil)
			req.RemoteAddr = tt.peer
			req.Header.Set("Origin", tt.origin)
			if got := Preview(req); got != tt.want {
				t.Fatalf("Preview() = %v, want %v", got, tt.want)
			}
		})
	}
}
