package pdf

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/seiortech/mtools-sdk/pluginapi"
)

const (
	SharedPDFiumWASMVersion = "v1.21.4"
	SharedPDFiumWASMURL     = "https://raw.githubusercontent.com/klippa-app/go-pdfium/" + SharedPDFiumWASMVersion + "/internal/pdfium_wasm/pdfium.wasm"
	SharedPDFiumWASMSHA256  = "e6f77e01dce34de05ad62515114152da580b64c23871e3e3e2afef3f7bb88ade"
	maxPDFiumWASMBytes      = 32 << 20 // 32 MiB hard cap
)

var (
	ErrPDFiumDownloadChecksum = errors.New("pdfium.wasm checksum mismatch")
	ErrPDFiumDownloadInvalid  = errors.New("downloaded file is not a valid WebAssembly module")
)

var wasmMagicHeader = []byte{0x00, 'a', 's', 'm'}

func isRestrictedSSRFIP(ip net.IP) bool {
	return ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified())
}

func defaultPDFiumHTTPClient() *http.Client {
	baseTransport, ok := http.DefaultTransport.(*http.Transport)
	var transport *http.Transport
	if ok && baseTransport != nil {
		transport = baseTransport.Clone()
	} else {
		transport = &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			TLSHandshakeTimeout: 15 * time.Second,
		}
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	} else {
		transport.TLSClientConfig.MinVersion = tls.VersionTLS12
	}
	dialer := &net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}
	transport.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, err
		}
		if ip := net.ParseIP(host); ip != nil {
			if isRestrictedSSRFIP(ip) {
				return nil, errors.New("refusing private/loopback IP")
			}
			return dialer.DialContext(ctx, network, addr)
		}
		ips, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return nil, err
		}
		for _, ipAddr := range ips {
			if isRestrictedSSRFIP(ipAddr.IP) {
				return nil, errors.New("refusing private/loopback resolved IP")
			}
		}
		for _, ipAddr := range ips {
			conn, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(ipAddr.IP.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			err = dialErr
		}
		if err == nil {
			err = errors.New("no dialable IP addresses")
		}
		return nil, err
	}
	return &http.Client{
		Timeout:   5 * time.Minute,
		Transport: transport,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("too many redirects")
			}
			if !strings.EqualFold(req.URL.Scheme, "https") {
				return errors.New("refusing non-HTTPS redirect")
			}
			host := req.URL.Hostname()
			if strings.EqualFold(host, "localhost") {
				return errors.New("refusing loopback redirect")
			}
			if ip := net.ParseIP(host); isRestrictedSSRFIP(ip) {
				return errors.New("refusing private/loopback IP redirect")
			}
			return nil
		},
	}
}

func isValidSHA256Hex(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// DownloadPDFiumWASM downloads and verifies pdfium.wasm into targetPath atomically.
func DownloadPDFiumWASM(ctx context.Context, targetPath string, progress func(done float64, msg string)) error {
	return DownloadPDFiumWASMWithClient(ctx, defaultPDFiumHTTPClient(), SharedPDFiumWASMURL, SharedPDFiumWASMSHA256, targetPath, progress)
}

// DownloadPDFiumWASMWithClient downloads pdfium.wasm using the supplied HTTP client,
// verifying the WASM magic header and expected SHA-256 checksum before renaming into place.
func DownloadPDFiumWASMWithClient(ctx context.Context, client *http.Client, rawURL, expectedSHA256, targetPath string, progress func(done float64, msg string)) error {
	if strings.TrimSpace(targetPath) == "" {
		return ErrMissingOutput
	}
	expectedSHA256 = strings.TrimSpace(expectedSHA256)
	if !isValidSHA256Hex(expectedSHA256) {
		return fmt.Errorf("%w: expected SHA-256 digest is missing or invalid", ErrPDFiumDownloadChecksum)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if client == nil {
		client = defaultPDFiumHTTPClient()
	}
	if tr, ok := client.Transport.(*http.Transport); ok && tr != nil {
		defer tr.CloseIdleConnections()
	}
	log := pluginapi.LoggerFromContext(ctx).With("component", "download")
	start := time.Now()
	log.Info("pdfium download started", "target", filepath.Base(targetPath))

	parsedURL, parseErr := url.Parse(rawURL)
	if parseErr != nil || (parsedURL.Scheme != "https" && parsedURL.Scheme != "http") {
		return fmt.Errorf("invalid download URL")
	}

	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return fmt.Errorf("create pdfium directory: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return fmt.Errorf("build download request: %s", pluginapi.RedactString(err.Error()))
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Error("pdfium download request failed", "err", pluginapi.RedactString(err.Error()))
		return fmt.Errorf("download pdfium.wasm: %s", pluginapi.RedactString(err.Error()))
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		log.Error("pdfium download unexpected status", "status", resp.StatusCode)
		return fmt.Errorf("download pdfium.wasm: HTTP %d", resp.StatusCode)
	}
	if resp.ContentLength > maxPDFiumWASMBytes {
		log.Error("pdfium content-length exceeds limit", "bytes", resp.ContentLength)
		return fmt.Errorf("pdfium.wasm exceeds %d MiB limit", maxPDFiumWASMBytes>>20)
	}

	tmpFile, err := os.CreateTemp(filepath.Dir(targetPath), ".pdfium-*.wasm.tmp")
	if err != nil {
		log.Error("pdfium temp file creation failed", "err", pluginapi.RedactString(err.Error()))
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	hasher := sha256.New()
	limited := io.LimitReader(resp.Body, maxPDFiumWASMBytes+1)
	buf := make([]byte, 32*1024)
	var total int64
	var header [4]byte
	headerRead := 0
	lastReport := time.Now()

	for {
		if err := ctx.Err(); err != nil {
			_ = tmpFile.Close()
			return err
		}
		n, readErr := limited.Read(buf)
		if n > 0 {
			if total+int64(n) > maxPDFiumWASMBytes {
				_ = tmpFile.Close()
				return fmt.Errorf("pdfium.wasm exceeds %d MiB limit", maxPDFiumWASMBytes>>20)
			}
			if headerRead < len(header) {
				copied := copy(header[headerRead:], buf[:n])
				headerRead += copied
			}
			if _, wErr := tmpFile.Write(buf[:n]); wErr != nil {
				_ = tmpFile.Close()
				return fmt.Errorf("write temp pdfium.wasm: %w", wErr)
			}
			_, _ = hasher.Write(buf[:n])
			total += int64(n)
			if progress != nil && time.Since(lastReport) >= 120*time.Millisecond {
				done := 0.0
				msg := fmt.Sprintf("Downloading pdfium.wasm (%d KB)...", total/1024)
				if resp.ContentLength > 0 {
					done = float64(total) / float64(resp.ContentLength)
					if done > 0.99 {
						done = 0.99
					}
					msg = fmt.Sprintf("Downloading pdfium.wasm (%.0f%%)...", done*100)
				}
				progress(done, msg)
				lastReport = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = tmpFile.Close()
			return fmt.Errorf("read pdfium.wasm stream: %w", readErr)
		}
	}

	if err := tmpFile.Sync(); err != nil {
		_ = tmpFile.Close()
		return fmt.Errorf("sync temp pdfium.wasm: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return fmt.Errorf("close temp pdfium.wasm: %w", err)
	}

	if headerRead < len(wasmMagicHeader) || !bytes.Equal(header[:], wasmMagicHeader) {
		log.Error("pdfium download failed magic header check")
		return ErrPDFiumDownloadInvalid
	}

	gotSHA := hex.EncodeToString(hasher.Sum(nil))
	if !strings.EqualFold(gotSHA, expectedSHA256) {
		log.Error("pdfium checksum mismatch")
		return fmt.Errorf("%w: got %s, want %s", ErrPDFiumDownloadChecksum, gotSHA, expectedSHA256)
	}

	if err := replaceFileAtomic(tmpPath, targetPath); err != nil {
		log.Error("pdfium atomic install failed", "err", pluginapi.RedactString(err.Error()))
		return fmt.Errorf("install pdfium.wasm: %w", err)
	}
	cleanupTmp = false
	log.Info("pdfium download completed", "bytes", total, "duration_ms", time.Since(start).Milliseconds())
	if progress != nil {
		progress(1.0, "pdfium.wasm verified and ready")
	}
	return nil
}
