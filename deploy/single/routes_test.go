package single_test

import (
	"fmt"
	"os"
	"regexp"
	"testing"

	_ "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Check the full template before render.sh removes optional mail and media routes.
// New methods need an explicit decision even if the API already serves them.
func TestPublicRPCRoutes(t *testing.T) {
	template, err := os.ReadFile("nginx.conf.in")
	if err != nil {
		t.Fatal(err)
	}
	locations := regexp.MustCompile(`(?m)^\s*location (=|~) (\S+) \{`)
	var routes []*regexp.Regexp
	for _, match := range locations.FindAllStringSubmatch(string(template), -1) {
		pattern := match[2]
		if match[1] == "=" {
			pattern = "^" + regexp.QuoteMeta(pattern) + "$"
		}
		routes = append(routes, regexp.MustCompile(pattern))
	}
	count := 0
	check := func(path string, want int) {
		hits := 0
		for _, route := range routes {
			if route.MatchString(path) {
				hits++
			}
		}
		if hits != want {
			t.Errorf("%s matched %d locations, want %d", path, hits, want)
		}
	}
	// This deployment profile disables push registration.
	disabled := map[string]bool{
		"/api.v1.PushService/RegisterToken":   true,
		"/api.v1.PushService/UnregisterToken": true,
	}
	protoregistry.GlobalFiles.RangeFilesByPackage("api.v1", func(file protoreflect.FileDescriptor) bool {
		for i := range file.Services().Len() {
			service := file.Services().Get(i)
			check(fmt.Sprintf("/%s/Unknown", service.FullName()), 0)
			for j := range service.Methods().Len() {
				path := fmt.Sprintf("/%s/%s", service.FullName(), service.Methods().Get(j).Name())
				count++
				if disabled[path] {
					check(path, 0)
					delete(disabled, path)
				} else {
					check(path, 1)
				}
			}
		}
		return true
	})
	if count == 0 || len(disabled) != 0 {
		t.Fatalf("unexpected method inventory, count=%d unused exclusions=%v", count, disabled)
	}
	t.Logf("checked %d public methods", count)
}
