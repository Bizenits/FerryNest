// Package ignore provides built-in ignore templates and project type
// detection, so users never have to write .stignore files by hand.
package ignore

import (
	"os"
	"path/filepath"
	"strings"
)

type Template struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Patterns    []string `json:"patterns"`
	Markers     []string `json:"-"` // files whose presence suggests the template
	DirMarkers  []string `json:"-"` // folders whose presence suggests the template
}

// Base patterns are always applied: OS junk and temporary files.
var Base = []string{
	"(?d).DS_Store", "(?d)._*", "(?d)Thumbs.db", "(?d)ehthumbs.db", "(?d)desktop.ini",
	"(?d).Spotlight-V100", "(?d).Trashes", "(?d).fseventsd", "(?d).TemporaryItems",
	"(?d)$RECYCLE.BIN", "(?d).Trash-*", "(?d)~$*", "(?d).~lock.*#", "(?d)*.crdownload", "(?d)*.part",
}

var Templates = []Template{
	{ID: "node", Name: "前端 / Node.js", Description: "依赖与构建缓存（node_modules、.next 等）",
		Patterns: []string{"(?d)node_modules", "(?d).next", "(?d).nuxt", "(?d).turbo", "(?d).parcel-cache", "(?d).svelte-kit", "(?d).vite", "(?d).cache", "(?d).pnpm-store", "(?d).yarn/cache"},
		Markers:  []string{"package.json"}},
	{ID: "python", Name: "Python", Description: "虚拟环境与缓存（.venv、__pycache__ 等）",
		Patterns: []string{"(?d)__pycache__", "(?d)*.pyc", "(?d).venv", "(?d)venv", "(?d).mypy_cache", "(?d).pytest_cache", "(?d).ruff_cache", "(?d).tox", "(?d).ipynb_checkpoints"},
		Markers:  []string{"pyproject.toml", "requirements.txt", "setup.py", "Pipfile", "environment.yml"}},
	{ID: "rust", Name: "Rust", Description: "编译产物（target）",
		Patterns: []string{"(?d)target"}, Markers: []string{"Cargo.toml"}},
	{ID: "go", Name: "Go", Description: "本地工具缓存",
		Patterns: []string{"(?d).gocache"}, Markers: []string{"go.mod"}},
	{ID: "jvm", Name: "Java / Android", Description: "Gradle/Maven 构建产物",
		Patterns: []string{"(?d).gradle", "(?d)build", "(?d)out", "(?d).idea/workspace.xml", "(?d).cxx", "(?d)local.properties"},
		Markers:  []string{"build.gradle", "build.gradle.kts", "pom.xml", "settings.gradle"}},
	{ID: "apple", Name: "Xcode / iOS", Description: "DerivedData、Pods、用户状态",
		Patterns: []string{"(?d)DerivedData", "(?d)xcuserdata", "(?d)Pods", "(?d).build", "(?d)*.xcuserstate"},
		Markers:  []string{"Podfile", "Package.swift"}},
	{ID: "dotnet", Name: ".NET / C#", Description: "bin、obj 等构建目录",
		Patterns: []string{"(?d)bin", "(?d)obj", "(?d).vs", "(?d)packages"}, Markers: []string{"*.csproj", "*.sln"}},
	{ID: "design", Name: "设计素材", Description: "设计软件的临时/缓存文件",
		Patterns: []string{"(?d)*.tmp", "(?d)~*.tmp", "(?d)*.psb~", "(?d)*.sketch~", "(?d)Adobe Premiere Pro Auto-Save", "(?d)*.lck"}},
	// Two computers writing one .git folder can damage the repository, so
	// history stays with Git: push and pull it as usual. No "(?d)": the
	// folder must never be deleted because its project was deleted elsewhere.
	{ID: "git", Name: "排除 Git 仓库数据", Description: "不同步 .git 目录（各设备独立管理版本库）",
		Patterns: []string{".git"}, Markers: []string{".git"}, DirMarkers: []string{".git"}},
	// Per-computer state of AI agents and workbenches: local permission
	// overrides and session databases must not follow the project around.
	{ID: "agent-local", Name: "智能体本机配置", Description: "AI 智能体的本机设置与会话数据（.claude/settings.local.json、.octop、.mindpool）",
		Patterns:   []string{".claude/settings.local.json", "(?d).octop", "(?d).mindpool"},
		DirMarkers: []string{".claude", ".octop", ".mindpool"}},
	// Credentials. Syncthing uses the FIRST matching line, so the negation
	// must come before the pattern it overrides (".env.*"). "*.key" is left
	// out on purpose: Keynote presentations use that extension.
	{ID: "secrets", Name: "密钥与凭据", Description: "不同步 .env、私钥和证书（.env.example 仍然同步）",
		Patterns: []string{"!.env.example", ".env", ".env.*", "*.pem", "*.p12", "*.pfx", "id_rsa*", "id_ed25519*", "id_ecdsa*"},
		Markers:  []string{".env", ".env.*", "*.pem", "*.p12", "*.pfx"}},
	// Large model files: optional, never selected automatically.
	{ID: "ml-weights", Name: "模型权重文件", Description: "不同步大模型权重（.safetensors、.gguf、.ckpt、.onnx）",
		Patterns: []string{"*.safetensors", "*.gguf", "*.ckpt", "*.onnx"}},
}

func ByID(id string) *Template {
	for i := range Templates {
		if Templates[i].ID == id {
			return &Templates[i]
		}
	}
	return nil
}

// Render produces the final ignore lines for a space.
func Render(templates []string, custom string) []string {
	out := append([]string(nil), Base...)
	seen := map[string]bool{}
	for _, l := range out {
		seen[l] = true
	}
	add := func(l string) {
		l = strings.TrimRight(l, "\r")
		if strings.TrimSpace(l) == "" || seen[l] {
			return
		}
		seen[l] = true
		out = append(out, l)
	}
	for _, id := range templates {
		if t := ByID(id); t != nil {
			for _, p := range t.Patterns {
				add(p)
			}
		}
	}
	for _, l := range strings.Split(custom, "\n") {
		add(l)
	}
	return out
}

// Detect looks at the top two directory levels for project markers and
// returns the suggested template ids.
func Detect(root string) []string {
	found := map[string]bool{}
	var scan func(dir string, depth int)
	visited := 0
	scan = func(dir string, depth int) {
		entries, err := os.ReadDir(dir)
		if err != nil {
			return
		}
		for _, e := range entries {
			visited++
			if visited > 5000 {
				return
			}
			name := e.Name()
			if !e.IsDir() {
				for _, t := range Templates {
					for _, m := range t.Markers {
						if ok, _ := filepath.Match(m, name); ok {
							found[t.ID] = true
						}
					}
				}
				if strings.HasSuffix(name, ".xcodeproj") {
					found["apple"] = true
				}
				continue
			}
			if strings.HasSuffix(name, ".xcodeproj") || strings.HasSuffix(name, ".xcworkspace") {
				found["apple"] = true
			}
			for _, t := range Templates {
				for _, m := range t.DirMarkers {
					if name == m {
						found[t.ID] = true
					}
				}
			}
			if depth < 2 && !strings.HasPrefix(name, ".") && name != "node_modules" && name != "target" && name != "vendor" {
				scan(filepath.Join(dir, name), depth+1)
			}
		}
	}
	scan(root, 0)
	var out []string
	for _, t := range Templates {
		if found[t.ID] {
			out = append(out, t.ID)
		}
	}
	return out
}
