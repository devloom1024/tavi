package javarun

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"tavi/internal/i18n"
)

type pom struct {
	Packaging string   `xml:"packaging"`
	Modules   []string `xml:"modules>module"`
	Build     struct {
		SourceDirectory string `xml:"sourceDirectory"`
	} `xml:"build"`
}

func readPOM(dir string) (pom, error) {
	var project pom
	path := filepath.Join(dir, "pom.xml")
	data, err := os.ReadFile(path)
	if err != nil {
		return project, err
	}
	if err := xml.Unmarshal(data, &project); err != nil {
		return project, i18n.Errorf("read Maven project %q: %w", path, err)
	}
	return project, nil
}

// Use the nearest POM, then follow ancestor aggregators that actually include it.
func findMavenRoot(dir, boundary string) (string, error) {
	var root, gradle string
	for current := dir; ; current = filepath.Dir(current) {
		project, err := readPOM(current)
		switch {
		case err == nil && root == "":
			if gradle != "" {
				return "", i18n.Errorf("Gradle projects are not supported for Java project runs: %q", gradle)
			}
			root = current
		case err == nil:
			for _, module := range project.Modules {
				if filepath.Join(current, filepath.FromSlash(strings.TrimSpace(module))) == root {
					root = current
					break
				}
			}
		case !errors.Is(err, os.ErrNotExist):
			return "", err
		}
		if root == "" && gradle == "" {
			for _, marker := range []string{"settings.gradle", "settings.gradle.kts", "build.gradle", "build.gradle.kts"} {
				if _, err := os.Stat(filepath.Join(current, marker)); err == nil {
					gradle = current
					break
				}
			}
		}
		if current == boundary || filepath.Dir(current) == current {
			break
		}
	}
	if root == "" && gradle != "" {
		return "", i18n.Errorf("Gradle projects are not supported for Java project runs: %q", gradle)
	}
	return root, nil
}

type sourceRoot struct {
	Dir    string
	Module string
}

func (p Project) sourceRoots() ([]sourceRoot, error) {
	if p.Kind == Source {
		return []sourceRoot{{Dir: p.Root}}, nil
	}
	var roots []sourceRoot
	seen := make(map[string]bool)
	var visit func(string) error
	visit = func(module string) error {
		dir := filepath.Join(p.Root, module)
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return err
		}
		if seen[realDir] {
			return nil
		}
		seen[realDir] = true
		project, err := readPOM(dir)
		if err != nil {
			return err
		}
		if strings.TrimSpace(project.Packaging) != "pom" {
			source := strings.TrimSpace(project.Build.SourceDirectory)
			source = strings.NewReplacer("${project.basedir}", dir, "${basedir}", dir).Replace(source)
			if source == "" || strings.Contains(source, "${") {
				source = "src/main/java"
			}
			if !filepath.IsAbs(source) {
				source = filepath.Join(dir, filepath.FromSlash(source))
			}
			roots = append(roots, sourceRoot{Dir: source, Module: module})
		}
		for _, name := range project.Modules {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			next := filepath.Join(module, filepath.FromSlash(name))
			if filepath.IsAbs(name) || !filepath.IsLocal(next) {
				return i18n.Errorf("Maven module must be a path relative to the project root: %q", name)
			}
			if err := visit(next); err != nil {
				return err
			}
		}
		return nil
	}
	err := visit(".")
	return roots, err
}
