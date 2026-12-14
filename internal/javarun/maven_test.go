package javarun

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"tavi/internal/tools/maven"
)

func TestMavenBuildCommandUsesDependencyPluginFileOutput(t *testing.T) {
	projectDir := t.TempDir()
	moduleDir := filepath.Join(projectDir, "apps", "api")
	mavenHome := t.TempDir()
	for _, dir := range []string{moduleDir, filepath.Join(mavenHome, "boot"), filepath.Join(mavenHome, "bin")} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for path, data := range map[string]string{
		filepath.Join(moduleDir, "pom.xml"):                              "<project/>",
		filepath.Join(mavenHome, "boot", "plexus-classworlds-2.8.0.jar"): "",
		filepath.Join(mavenHome, "bin", "m2.conf"):                       "",
	} {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}

	cmd, err := MavenBuildCommand(t.Context(), maven.Config{
		JavaCmd:    "/fake/bin/java",
		MavenHome:  mavenHome,
		ProjectDir: projectDir,
	}, filepath.Join("apps", "api"))
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmd.Args, " ")
	for _, want := range []string{
		"--projects ./apps/api --also-make",
		"-Dmdep.includeScope=runtime",
		"-Dmdep.outputFile=<classpath file>",
		"compile " + mavenDependencyPluginGoal,
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected %q in command args %q", want, joined)
		}
	}
}

func TestReadMavenModuleMetaAndOutputDir(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	child := filepath.Join(root, "apps", "api")
	custom := filepath.Join(root, "custom")
	standalone := filepath.Join(root, "standalone")
	for _, dir := range []string{child, custom, standalone} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(root, "pom.xml"): `<project>
			<groupId>com.example</groupId>
			<artifactId>parent</artifactId>
			<build><directory>out</directory></build>
		</project>`,
		filepath.Join(child, "pom.xml"): `<project>
			<parent>
				<groupId>com.example</groupId>
				<relativePath>../../pom.xml</relativePath>
			</parent>
			<artifactId>api</artifactId>
		</project>`,
		filepath.Join(custom, "pom.xml"): `<project>
			<groupId>com.example.custom</groupId>
			<artifactId>worker</artifactId>
			<build>
				<directory>${project.basedir}/build-out</directory>
				<outputDirectory>${project.build.directory}/main-classes</outputDirectory>
			</build>
		</project>`,
		filepath.Join(standalone, "pom.xml"): `<project>
			<parent>
				<groupId>com.external</groupId>
				<relativePath/>
			</parent>
			<artifactId>solo</artifactId>
		</project>`,
	}
	for path, data := range files {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}

	gotChild, err := readMavenModuleMeta(child)
	if err != nil {
		t.Fatal(err)
	}
	if gotChild.GroupID != "com.example" || gotChild.ArtifactID != "api" || gotChild.OutputDir != filepath.Join(child, "out", "classes") {
		t.Fatalf("child meta = %+v", gotChild)
	}

	gotCustom, err := readMavenModuleMeta(custom)
	if err != nil {
		t.Fatal(err)
	}
	if gotCustom.GroupID != "com.example.custom" || gotCustom.ArtifactID != "worker" || gotCustom.OutputDir != filepath.Join(custom, "build-out", "main-classes") {
		t.Fatalf("custom meta = %+v", gotCustom)
	}

	gotStandalone, err := readMavenModuleMeta(standalone)
	if err != nil {
		t.Fatal(err)
	}
	if gotStandalone.GroupID != "com.external" || gotStandalone.ArtifactID != "solo" || gotStandalone.OutputDir != filepath.Join(standalone, "target", "classes") {
		t.Fatalf("standalone meta = %+v", gotStandalone)
	}
}

func TestMavenClasspathOutputPaths(t *testing.T) {
	dir := t.TempDir()
	argPath, readPath := mavenClasspathOutputPaths(dir, mavenModuleMeta{GroupID: "com.example", ArtifactID: "api-service"})
	if argPath != filepath.Join(dir, "${project.groupId}_${project.artifactId}.cp") {
		t.Fatalf("argPath = %q", argPath)
	}
	if readPath != filepath.Join(dir, "com.example_api-service.cp") {
		t.Fatalf("readPath = %q", readPath)
	}

	argPath, readPath = mavenClasspathOutputPaths(dir, mavenModuleMeta{GroupID: "${project.parent.groupId}", ArtifactID: "api"})
	wantFallback := filepath.Join(dir, "classpath.txt")
	if argPath != wantFallback || readPath != wantFallback {
		t.Fatalf("expected fallback %q, got arg=%q read=%q", wantFallback, argPath, readPath)
	}
}

func TestAssembleClasspath(t *testing.T) {
	dir := t.TempDir()
	classesDir := filepath.Join(dir, "target", "classes")
	if err := os.MkdirAll(classesDir, 0755); err != nil {
		t.Fatal(err)
	}

	sep := string(os.PathListSeparator)
	raw := strings.Join([]string{" /a/one.jar ", " /b/two.jar ", " /a/one.jar ", " " + classesDir + "\n"}, sep)
	got := assembleClasspath(classesDir, raw, sep)
	want := []string{classesDir, "/a/one.jar", "/b/two.jar"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	// Zero external dependencies still keeps existing module outputDir.
	gotOnlyModule := assembleClasspath(classesDir, "   \n", sep)
	if !reflect.DeepEqual(gotOnlyModule, []string{classesDir}) {
		t.Fatalf("got %v, want [%s]", gotOnlyModule, classesDir)
	}

	// Missing outputDir with empty deps produces empty slice.
	gotEmpty := assembleClasspath(filepath.Join(dir, "missing"), "", sep)
	if len(gotEmpty) != 0 {
		t.Fatalf("expected empty classpath, got %v", gotEmpty)
	}
}

func TestMavenClasspathIntegrationWithMultiModuleReactor(t *testing.T) {
	mvnBin, err := exec.LookPath("mvn")
	if err != nil {
		t.Skip("mvn is unavailable")
	}
	javaBin, err := exec.LookPath("java")
	if err != nil {
		t.Skip("java is unavailable")
	}
	mvnReal, err := filepath.EvalSymlinks(mvnBin)
	if err != nil {
		t.Skip("cannot resolve mvn path")
	}
	mavenHome := filepath.Dir(filepath.Dir(mvnReal))
	if _, err := os.Stat(filepath.Join(mavenHome, "bin", "m2.conf")); err != nil {
		t.Skip("cannot infer MAVEN_HOME from mvn binary")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"pom.xml": `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <groupId>com.tavi.it</groupId>
  <artifactId>reactor-root</artifactId>
  <version>1.0.0-SNAPSHOT</version>
  <packaging>pom</packaging>
  <modules><module>core</module><module>app</module></modules>
</project>`,
		"core/pom.xml": `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent><groupId>com.tavi.it</groupId><artifactId>reactor-root</artifactId><version>1.0.0-SNAPSHOT</version></parent>
  <artifactId>core</artifactId>
</project>`,
		"core/src/main/java/demo/Greet.java": `package demo;
public class Greet { public static String hi() { return "hello-from-reactor-core"; } }`,
		"app/pom.xml": `<project xmlns="http://maven.apache.org/POM/4.0.0">
  <modelVersion>4.0.0</modelVersion>
  <parent><groupId>com.tavi.it</groupId><artifactId>reactor-root</artifactId><version>1.0.0-SNAPSHOT</version></parent>
  <artifactId>app</artifactId>
  <dependencies>
    <dependency><groupId>com.tavi.it</groupId><artifactId>core</artifactId><version>1.0.0-SNAPSHOT</version></dependency>
  </dependencies>
</project>`,
		"app/src/main/java/demo/Main.java": `package demo;
public class Main { public static void main(String[] args) { System.out.println(Greet.hi()); } }`,
	}
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}

	build, err := MavenBuildCommand(t.Context(), maven.Config{
		JavaCmd:    javaBin,
		MavenHome:  mavenHome,
		ProjectDir: root,
	}, "app")
	if err != nil {
		t.Fatal(err)
	}
	var diag bytes.Buffer
	cp, err := MavenClasspath(build, "app", &diag)
	if err != nil {
		t.Fatalf("MavenClasspath failed: %v\n%s", err, diag.String())
	}

	appClasses := filepath.Join(root, "app", "target", "classes")
	coreClasses := filepath.Join(root, "core", "target", "classes")
	if len(cp) < 2 || filepath.Clean(cp[0]) != filepath.Clean(appClasses) {
		t.Fatalf("expected app classes first (%q), got %v", appClasses, cp)
	}
	foundCore := false
	for _, entry := range cp {
		if strings.HasSuffix(filepath.ToSlash(entry), "/core/target/classes") {
			foundCore = true
			break
		}
	}
	if !foundCore {
		t.Fatalf("expected core target/classes (%q) in classpath %v", coreClasses, cp)
	}

	// Execute with both argfile and manifest strategies to verify real JVM execution end-to-end.
	for _, mode := range []ShortenMode{ShortenArgfile, ShortenManifest} {
		prepared, err := PrepareLaunch(t.Context(), LaunchSpec{
			JavaCmd:   javaBin,
			WorkDir:   root,
			Classpath: cp,
			Entry:     "demo.Main",
			Shorten:   mode,
		})
		if err != nil {
			t.Fatalf("PrepareLaunch(%s) failed: %v", mode, err)
		}
		out, err := exec.CommandContext(t.Context(), javaBin, prepared.Args...).CombinedOutput()
		prepared.Cleanup()
		if err != nil {
			t.Fatalf("java (%s) failed: %v\n%s", mode, err, string(out))
		}
		if strings.TrimSpace(string(out)) != "hello-from-reactor-core" {
			t.Fatalf("java (%s) output = %q", mode, string(out))
		}
	}
}
