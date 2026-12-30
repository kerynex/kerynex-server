//go:build e2e && pressure

package e2etest

import (
	"bytes"
	"crypto/rand"
	"fmt"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	apiv1 "github.com/kerynex/kerynex-proto/gen/go/api/v1"
	sharedv1 "github.com/kerynex/kerynex-proto/gen/go/shared/v1"
	"github.com/stretchr/testify/require"
)

// Requires an isolated instance with the single-host TLS proxy and an empty
// bucket. Retry only explicit admission failures and never log signed URLs.
func TestMediaPressure(t *testing.T) {
	client := storageHTTP(t)
	client.Timeout = 30 * time.Second
	for round := 1; round <= 4; round++ {
		for _, load := range []struct{ parallel, each, size int }{{1, 1, 100 << 20}, {2, 1, 100 << 20}, {4, 1, 32 << 20}, {8, 1, 16 << 20}, {8, 16, 64 << 10}} {
			tokens := make([]string, load.parallel)
			for i := range tokens {
				_, tokens[i] = env.RegisterUser(t)
			}
			var limited, done atomic.Int64
			start := time.Now()
			t.Run(fmt.Sprintf("round%d/%dx%dx%d", round, load.parallel, load.each, load.size), func(t *testing.T) {
				for i, token := range tokens {
					t.Run(fmt.Sprint(i), func(t *testing.T) {
						t.Parallel()
						for range load.each {
							data := make([]byte, load.size)
							_, err := rand.Read(data)
							require.NoError(t, err)
							target := prepareFile(t, token, sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE, "application/octet-stream", len(data))
							request := func(method, url string) {
								for attempt := 0; attempt < 50; attempt++ {
									var body io.Reader
									if method == http.MethodPut {
										body = bytes.NewReader(data)
									}
									req, err := http.NewRequestWithContext(t.Context(), method, url, body)
									if err != nil {
										t.Fatal("invalid storage request")
									}
									if method == http.MethodPut {
										for k, v := range target.Headers {
											req.Header.Set(k, v)
										}
									}
									res, err := client.Do(req)
									if err != nil {
										t.Fatal("storage transport failed")
									}
									got, err := io.ReadAll(io.LimitReader(res.Body, int64(len(data))+1))
									res.Body.Close()
									if err != nil {
										t.Fatal("storage read failed")
									}
									if res.StatusCode == http.StatusTooManyRequests {
										limited.Add(1)
										time.Sleep(time.Duration(100+i*23+attempt*10) * time.Millisecond)
										continue
									}
									require.Equal(t, http.StatusOK, res.StatusCode)
									if method == http.MethodGet {
										require.True(t, bytes.Equal(got, data))
									}
									return
								}
								t.Fatal("storage admission retry exhausted")
							}
							request(http.MethodPut, target.UploadUrl)
							file := finishFile(t, token, target)
							dl, err := env.Media.GetDownloadURL(t.Context(), WithAuth(token, &apiv1.GetDownloadURLRequest{FileId: file.FileId}))
							require.NoError(t, err)
							request(http.MethodGet, dl.Msg.Url)
							done.Add(1)
						}
					})
				}
			})
			t.Logf("round=%d parallel=%d size=%d files=%d limited=%d ms=%d", round, load.parallel, load.size, done.Load(), limited.Load(), time.Since(start).Milliseconds())
			require.EqualValues(t, load.parallel*load.each, done.Load())
		}
	}
}

// Occupy both slots with real request bodies. A third large PUT must be
// rejected while a small transfer can still complete on a separate connection.
func TestMediaAdmission(t *testing.T) {
	_, token := env.RegisterUser(t)
	const size = 10_000_000
	const msg = sharedv1.MediaPurpose_MEDIA_PURPOSE_MESSAGE
	const mime = "application/octet-stream"
	data := make([]byte, size)
	_, err := rand.Read(data)
	require.NoError(t, err)
	status := make(chan int, 2)
	var writers []*io.PipeWriter
	for range 2 {
		target := prepareFile(t, token, msg, mime, size)
		r, w := io.Pipe()
		writers = append(writers, w)
		t.Cleanup(func() { _ = w.Close(); _ = r.Close() })
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPut, target.UploadUrl, r)
		if err != nil {
			t.Fatal("invalid admission request")
		}
		req.ContentLength = size
		for k, v := range target.Headers {
			req.Header.Set(k, v)
		}
		client := storageHTTP(t)
		client.Timeout = 20 * time.Second
		go func() {
			resp, err := client.Do(req)
			if err != nil {
				status <- 0
				return
			}
			resp.Body.Close()
			status <- resp.StatusCode
		}()
		_, err = w.Write(data[:65536])
		require.NoError(t, err)
	}
	time.Sleep(200 * time.Millisecond)
	third := prepareFile(t, token, msg, mime, size)
	require.Equal(t, http.StatusTooManyRequests, putFile(t, third, data))
	small := prepareFile(t, token, msg, mime, 1024)
	require.Equal(t, http.StatusOK, putFile(t, small, data[:1024]))
	for _, w := range writers {
		_, err = w.Write(data[65536:])
		require.NoError(t, err)
		require.NoError(t, w.Close())
	}
	for range 2 {
		require.Equal(t, http.StatusOK, <-status)
	}
	require.Equal(t, http.StatusOK, putFile(t, third, data))
	finishFile(t, token, third)
}
