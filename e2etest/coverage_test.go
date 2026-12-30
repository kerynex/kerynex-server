//go:build e2e

package e2etest

import (
	"context"
	"fmt"
	"slices"
	"sync"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Record only decoded successes. HTTP status alone cannot prove the client
// understood a response. Do not include identities, payloads or headers.
type rpcCoverage struct {
	mu          sync.Mutex
	calls       map[string]int
	contentType string
}

func (c *rpcCoverage) observe(next connect.UnaryFunc) connect.UnaryFunc {
	return func(ctx context.Context, req connect.AnyRequest) (connect.AnyResponse, error) {
		res, err := next(ctx, req)
		if err != nil {
			return res, err
		}
		if req.Header().Get("Content-Type") != c.contentType || res.Header().Get("Content-Type") != c.contentType {
			return nil, fmt.Errorf("unexpected codec on %s", req.Spec().Procedure)
		}
		c.mu.Lock()
		c.calls[req.Spec().Procedure]++
		c.mu.Unlock()
		return res, nil
	}
}

func (c *rpcCoverage) report() bool {
	var methods []string
	protoregistry.GlobalFiles.RangeFilesByPackage("api.v1", func(file protoreflect.FileDescriptor) bool {
		services := file.Services()
		for i := range services.Len() {
			service := services.Get(i)
			for j := range service.Methods().Len() {
				methods = append(methods, fmt.Sprintf("/%s/%s", service.FullName(), service.Methods().Get(j).Name()))
			}
		}
		return true
	})
	slices.Sort(methods)
	c.mu.Lock()
	defer c.mu.Unlock()
	ok := len(methods) > 0 && len(methods) == len(c.calls)
	for _, path := range methods {
		fmt.Printf("RPC %s %d\n", path, c.calls[path])
		if c.calls[path] == 0 {
			ok = false
		}
	}
	return ok
}
