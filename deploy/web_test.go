package deploy_test

import (
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func requireWebConfig(t *testing.T, name, text string, fragments ...string) {
	t.Helper()
	for _, fragment := range fragments {
		if !strings.Contains(text, fragment) {
			t.Errorf("%s missing %q", name, fragment)
		}
	}
}

func TestDockerReleaseBadges(t *testing.T) {
	for _, name := range []string{"README.md", "README.en.md"} {
		readme := readRepoFile(t, "../"+name)
		requireWebConfig(t, name, readme, "github/v/release/margbug01/MyDouyin",
			"mobile-latest.json&query=%24.version", "companion-latest.json&query=%24.version",
			"update-linux-amd64.json&query=%24.version")
	}
}

func TestWebDockerfile(t *testing.T) {
	preamble, stages := parseDockerfile(t, readRepoFile(t, "../Dockerfile.web"))
	if len(stages) != 2 {
		t.Fatalf("want builder and runtime, got %d stages", len(stages))
	}
	version := regexp.MustCompile(`(?m)^go (\d+\.\d+)`).FindStringSubmatch(readRepoFile(t, "../go.mod"))
	if len(version) != 2 {
		t.Fatal("missing Go version")
	}
	requireWebConfig(t, "Dockerfile.web", strings.Join(preamble, "\n"), "ARG GO_IMAGE=golang:"+version[1])
	builder, runtime := stages[0], stages[1]
	requireWebConfig(t, "builder", builder.from, "--platform=$BUILDPLATFORM")
	requireWebConfig(t, "builder", strings.Join(builder.instructions, "\n"), "ARG GOPROXY=", "ENV GOPROXY=${GOPROXY}",
		"ARG WEB_VERSION=", "COPY mygo.json", "-X douyin/internal/webclient.Version=${WEB_VERSION}",
		"CGO_ENABLED=0", "GOOS=${TARGETOS", "GOARCH=${TARGETARCH", "go build", "-tags mydouyin_web", "-o /out/mydouyin-web ./cmd/mydouyin-web")
	// The default MYDOUYIN_WEB_TRANSCODE_H264=auto needs ffmpeg in the image (#944).
	requireWebConfig(t, "runtime", strings.Join(runtime.instructions, "\n"), "ARG APT_MIRROR=", "ARG INSTALL_FFMPEG=1",
		"apt-get install -y --no-install-recommends ffmpeg", "MYDOUYIN_DATA_DIR=/data",
		"COPY --from=builder /out/mydouyin-web /usr/local/bin/mydouyin-web", `VOLUME ["/data"]`, "MYDOUYIN_WEB_ADDR=0.0.0.0:8080",
		`ENTRYPOINT ["/usr/local/bin/mydouyin-web"]`)
	var user, health string
	var ports []string
	for _, line := range runtime.instructions {
		switch strings.Fields(line)[0] {
		case "USER":
			user = line
		case "EXPOSE":
			ports = append(ports, strings.Fields(line)[1:]...)
		case "HEALTHCHECK":
			health = line
		}
	}
	if user != "USER 10001:10001" || strings.Join(ports, " ") != "8080/tcp" {
		t.Errorf("unexpected runtime user or ports: %s %v", user, ports)
	}
	requireWebConfig(t, "healthcheck", health, "curl -fsS", "127.0.0.1:", "/healthz")
}

func TestWebComposeAndPublishing(t *testing.T) {
	const image = "ghcr.io/margbug01/mydouyin-web"
	compose := readRepoFile(t, "../docker-compose.web.yml")
	requireWebConfig(t, "compose alternatives", compose, "ghcr.nju.edu.cn/margbug01/mydouyin-web", "dockerfile: Dockerfile.web")
	active := regexp.MustCompile(`(?m)^\s*#.*$`).ReplaceAllString(compose, "")
	requireWebConfig(t, "compose", active, "mydouyin-web:", "image: "+image+":latest", `"8080:8080/tcp"`,
		"${MYDOUYIN_WEB_PASSWORD:-}", "${MYDOUYIN_PROXY:-}", `MYDOUYIN_WEB_TRANSCODE_H264: "${MYDOUYIN_WEB_TRANSCODE_H264:-auto}"`,
		"web-data:/data", "\n  web-data:")
	if strings.Contains(active, "mydouyin-companion") || strings.Contains(active, "build:") {
		t.Fatal("the default web deployment must run independently from a prebuilt image")
	}
	workflow := readRepoFile(t, filepath.Join("..", ".github", "workflows", "web-docker.yml"))
	requireWebConfig(t, "web workflow", workflow, "packages: write", "WEB_VERSION=${{ steps.ver.outputs.version }}", "images: "+image, "file: Dockerfile.web",
		"platforms: linux/amd64,linux/arm64", "push: true", "type=raw,value=latest")
}
