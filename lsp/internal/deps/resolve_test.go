package deps

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

// fixture writes files into an offline maven cache and returns a resolver over it.
func fixture(t *testing.T, files map[string]string) *Resolver {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return &Resolver{F: &Fetcher{CacheDir: dir, Offline: true}}
}

const parentPOM = `<project>
  <groupId>org.example</groupId><artifactId>parent</artifactId><version>1.0</version>
  <packaging>pom</packaging>
  <properties><lib.version>2.5</lib.version><other>x</other></properties>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>managed</artifactId><version>${lib.version}</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>bom</artifactId><version>3.0</version><type>pom</type><scope>import</scope></dependency>
  </dependencies></dependencyManagement>
  <dependencies>
    <dependency><groupId>org.example</groupId><artifactId>inherited</artifactId><version>1.1</version></dependency>
  </dependencies>
</project>`

const bomPOM = `<project>
  <groupId>org.example</groupId><artifactId>bom</artifactId><version>3.0</version>
  <packaging>pom</packaging>
  <dependencyManagement><dependencies>
    <dependency><groupId>org.example</groupId><artifactId>fromBom</artifactId><version>9.9</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>managed</artifactId><version>0.0.1</version></dependency>
  </dependencies></dependencyManagement>
</project>`

const childPOM = `<?xml version="1.0" encoding="UTF-8"?>
<project>
  <parent><groupId>org.example</groupId><artifactId>parent</artifactId><version>1.0</version></parent>
  <artifactId>child</artifactId>
  <version>4.2</version>
  <properties><own>7</own></properties>
  <dependencies>
    <dependency><groupId>org.example</groupId><artifactId>managed</artifactId></dependency>
    <dependency><groupId>org.example</groupId><artifactId>fromBom</artifactId></dependency>
    <dependency><groupId>org.example</groupId><artifactId>explicit</artifactId><version>${own}.0</version><scope>runtime</scope></dependency>
    <dependency><groupId>${project.groupId}</groupId><artifactId>sibling</artifactId><version>${project.version}</version></dependency>
    <dependency><groupId>org.example</groupId><artifactId>testonly</artifactId><version>1</version><scope>test</scope></dependency>
    <dependency><groupId>org.example</groupId><artifactId>provided</artifactId><version>1</version><scope>provided</scope></dependency>
    <dependency><groupId>org.example</groupId><artifactId>opt</artifactId><version>1</version><optional>true</optional></dependency>
    <dependency><groupId>org.example</groupId><artifactId>ranged</artifactId><version>[1.2,2.0)</version></dependency>
  </dependencies>
</project>`

func TestPOMParsing(t *testing.T) {
	r := fixture(t, map[string]string{
		"org/example/parent/1.0/parent-1.0.pom": parentPOM,
		"org/example/bom/3.0/bom-3.0.pom":       bomPOM,
		"org/example/child/4.2/child-4.2.pom":   childPOM,
	})
	p, err := r.loadPOM(Coord{"org.example", "child", "4.2"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.props["lib.version"] != "2.5" || p.props["own"] != "7" {
		t.Errorf("props: %v", p.props)
	}
	if p.props["project.groupId"] != "org.example" || p.props["project.version"] != "4.2" {
		t.Errorf("implicit props: %v", p.props)
	}
	if p.managed["org.example:managed"] != "2.5" {
		t.Errorf("parent dependencyManagement should beat imported BOM: %q", p.managed["org.example:managed"])
	}
	if p.managed["org.example:fromBom"] != "9.9" {
		t.Errorf("BOM import: %v", p.managed)
	}
	var got []string
	for _, d := range p.deps {
		got = append(got, d.String())
	}
	sort.Strings(got)
	want := []string{
		"org.example:explicit:7.0",
		"org.example:fromBom:9.9",
		"org.example:inherited:1.1",
		"org.example:managed:2.5",
		"org.example:ranged:1.2",
		"org.example:sibling:4.2",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("deps:\n got %v\nwant %v", got, want)
	}
}

func TestPOMPackagingAndLatin1(t *testing.T) {
	r := fixture(t, map[string]string{
		"a/b/1/b-1.pom": "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?>\n<project><groupId>a</groupId><artifactId>b</artifactId><version>1</version><packaging>aar</packaging><name>Caf\xe9</name></project>",
	})
	p, err := r.loadPOM(Coord{"a", "b", "1"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if p.packaging != "aar" {
		t.Errorf("packaging %q", p.packaging)
	}
}

func TestPOMMissing(t *testing.T) {
	r := fixture(t, nil)
	if _, err := r.loadPOM(Coord{"x", "y", "1"}, 0); err == nil {
		t.Error("expected error")
	}
}

// ---------------------------------------------------------------- module metadata

func module(t *testing.T, json string) *moduleInfo {
	t.Helper()
	r := fixture(t, map[string]string{"g/m/1.0/m-1.0.module": json})
	m, err := r.loadModule(Coord{"g", "m", "1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestModuleSelectsAndroidOverCommon(t *testing.T) {
	m := module(t, `{"component":{"group":"g","module":"m","version":"1.0"},"variants":[
	 {"name":"metadataApiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"kotlin-metadata","org.jetbrains.kotlin.platform.type":"common"},
	  "dependencies":[{"group":"c","module":"common-only","version":{"requires":"1"}}]},
	 {"name":"jvmApiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","org.jetbrains.kotlin.platform.type":"jvm"},
	  "dependencies":[{"group":"j","module":"jvm-dep","version":{"requires":"2"}}],"files":[{"name":"m.jar","url":"m-jvm-1.0.jar"}]},
	 {"name":"androidApiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","org.jetbrains.kotlin.platform.type":"androidJvm","org.gradle.jvm.environment":"android"},
	  "dependencies":[{"group":"a","module":"android-dep","version":{"requires":"3"}}],"files":[{"name":"m.aar","url":"m-1.0.aar"}]},
	 {"name":"sources","attributes":{"org.gradle.category":"documentation","org.gradle.docstype":"sources","org.gradle.usage":"java-runtime"}},
	 {"name":"nativeApi","attributes":{"org.gradle.category":"library","org.gradle.usage":"kotlin-api","org.jetbrains.kotlin.platform.type":"native"}}
	]}`)
	if len(m.deps) != 1 || m.deps[0] != (Coord{"a", "android-dep", "3"}) {
		t.Errorf("deps = %+v", m.deps)
	}
	if len(m.files) != 1 || m.files[0] != "m-1.0.aar" {
		t.Errorf("files = %v", m.files)
	}
}

func TestModuleReleaseOverDebug(t *testing.T) {
	m := module(t, `{"variants":[
	 {"name":"debugApiElements-published","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","com.android.build.api.attributes.BuildTypeAttr":"debug"},
	  "dependencies":[{"group":"d","module":"debug-dep","version":{"requires":"1"}}]},
	 {"name":"releaseApiElements-published","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","com.android.build.api.attributes.BuildTypeAttr":"release"},
	  "dependencies":[{"group":"r","module":"release-dep","version":{"requires":"1"}}]}
	]}`)
	if len(m.deps) != 1 || m.deps[0].Group != "r" {
		t.Errorf("deps = %+v", m.deps)
	}
}

func TestModuleApiOverRuntime(t *testing.T) {
	m := module(t, `{"variants":[
	 {"name":"runtimeElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-runtime"},"dependencies":[{"group":"rt","module":"x","version":{"requires":"1"}}]},
	 {"name":"apiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api"},"dependencies":[{"group":"api","module":"x","version":{"requires":"1"}}]}
	]}`)
	if len(m.deps) != 1 || m.deps[0].Group != "api" {
		t.Errorf("deps = %+v", m.deps)
	}
}

func TestModuleAvailableAt(t *testing.T) {
	m := module(t, `{"variants":[
	 {"name":"metadataApiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"kotlin-metadata","org.jetbrains.kotlin.platform.type":"common"}},
	 {"name":"androidApiElements-published","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","org.jetbrains.kotlin.platform.type":"androidJvm"},
	  "available-at":{"url":"../../m-android/1.0/m-android-1.0.module","group":"g","module":"m-android","version":"1.0"}}
	]}`)
	if m.redirect == nil || *m.redirect != (Coord{"g", "m-android", "1.0"}) {
		t.Errorf("redirect = %+v", m.redirect)
	}
	if len(m.deps) != 0 {
		t.Errorf("deps = %+v", m.deps)
	}
}

func TestModulePlatformDependenciesAndConstraints(t *testing.T) {
	m := module(t, `{"variants":[
	 {"name":"apiElements","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api"},
	  "dependencies":[
	   {"group":"p","module":"bom","version":{"requires":"5"},"attributes":{"org.gradle.category":"platform"}},
	   {"group":"e","module":"enforced","version":{"requires":"6"},"attributes":{"org.gradle.category":"enforced-platform"}},
	   {"group":"n","module":"normal","version":{"strictly":"[1.0,2.0)","prefer":"1.5"}}],
	  "dependencyConstraints":[{"group":"k","module":"constrained","version":{"requires":"8"}}]}
	]}`)
	if len(m.platforms) != 2 || m.platforms[0].Group != "p" || m.platforms[1].Group != "e" {
		t.Errorf("platforms = %+v", m.platforms)
	}
	if len(m.deps) != 1 || m.deps[0] != (Coord{"n", "normal", "1.0"}) {
		t.Errorf("deps = %+v", m.deps)
	}
	if len(m.constraints) != 1 || m.constraints[0].Version != "8" {
		t.Errorf("constraints = %+v", m.constraints)
	}
}

func TestModulePlatformOnly(t *testing.T) {
	m := module(t, `{"variants":[
	 {"name":"apiElements","attributes":{"org.gradle.category":"platform","org.gradle.usage":"java-api"},
	  "dependencyConstraints":[{"group":"a","module":"b","version":{"requires":"1.2"}},{"group":"a","module":"c","version":{"requires":"3"}}]}
	]}`)
	if len(m.constraints) != 2 || m.constraints[0].Version != "1.2" {
		t.Errorf("constraints = %+v", m.constraints)
	}
}

func TestModuleMalformed(t *testing.T) {
	r := fixture(t, map[string]string{"g/m/1.0/m-1.0.module": "{not json"})
	if _, err := r.loadModule(Coord{"g", "m", "1.0"}); err == nil {
		t.Error("expected error")
	}
}

// ---------------------------------------------------------------- end to end resolution

func TestResolveOffline(t *testing.T) {
	r := fixture(t, map[string]string{
		"app/root/1.0/root-1.0.pom": `<project><groupId>app</groupId><artifactId>root</artifactId><version>1.0</version>
		  <dependencies>
		   <dependency><groupId>app</groupId><artifactId>lib</artifactId><version>1.0</version></dependency>
		   <dependency><groupId>app</groupId><artifactId>other</artifactId><version>1.0</version></dependency></dependencies></project>`,
		"app/lib/1.0/lib-1.0.pom": `<project><groupId>app</groupId><artifactId>lib</artifactId><version>1.0</version>
		  <dependencies><dependency><groupId>app</groupId><artifactId>other</artifactId><version>1.10</version></dependency></dependencies></project>`,
		"app/other/1.0/other-1.0.pom":   `<project><groupId>app</groupId><artifactId>other</artifactId><version>1.0</version></project>`,
		"app/other/1.10/other-1.10.pom": `<project><groupId>app</groupId><artifactId>other</artifactId><version>1.10</version></project>`,
	})
	arts, err := r.Resolve(&Project{Deps: []Coord{{"app", "root", "1.0"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range arts {
		got = append(got, a.Coord.String())
	}
	want := []string{"app:lib:1.0", "app:other:1.10", "app:root:1.0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}

func TestResolveFollowsAvailableAtAndBOM(t *testing.T) {
	r := fixture(t, map[string]string{
		"x/bom/1/bom-1.pom": `<project><groupId>x</groupId><artifactId>bom</artifactId><version>1</version><packaging>pom</packaging>
		  <dependencyManagement><dependencies><dependency><groupId>x</groupId><artifactId>lib</artifactId><version>2.0</version></dependency></dependencies></dependencyManagement></project>`,
		"x/lib/2.0/lib-2.0.module": `{"variants":[{"name":"android","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api","org.jetbrains.kotlin.platform.type":"androidJvm"},
		  "available-at":{"group":"x","module":"lib-android","version":"2.0"}}]}`,
		"x/lib-android/2.0/lib-android-2.0.module": `{"variants":[{"name":"api","attributes":{"org.gradle.category":"library","org.gradle.usage":"java-api"},
		  "dependencies":[{"group":"x","module":"leaf","version":{"requires":"1"}}],"files":[{"name":"a.jar","url":"lib-android-2.0.jar"}]}]}`,
		"x/leaf/1/leaf-1.pom": `<project><groupId>x</groupId><artifactId>leaf</artifactId><version>1</version></project>`,
	})
	arts, err := r.Resolve(&Project{
		Platforms: []Coord{{"x", "bom", "1"}},
		Deps:      []Coord{{"x", "lib", ""}}, // version comes from the BOM
	})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, a := range arts {
		got = append(got, a.Coord.String())
	}
	want := []string{"x:leaf:1", "x:lib-android:2.0", "x:lib:2.0"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %v want %v", got, want)
	}
}
