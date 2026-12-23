# kotlin-lsp (Go)

[English](README.md) | Azərbaycanca

Go dilində yazılmış sürətli və minimal Kotlin Language Server. Tək statik binary-dir, xarici
asılılığı yoxdur (yalnız Go standart kitabxanası). JVM, Gradle və ya Kotlin kompilyatoru tələb
etmir və millisaniyələrlə açılır.

Hədəf: **Kotlin 2.3** sintaksisi (2.0-2.2 daxil).

Bu, kompilyator deyil. Diaqnostikalar elə qurulub ki, bildirilən xəta həqiqi xəta olsun
("sıfır yalançı pozitiv"); analiz əmin olmadıqda susur. Bax:
[Unresolved-reference yoxlaması necə qərar verir və məhdudiyyətləri](#unresolved-reference-yoxlaması-necə-qərar-verir-və-məhdudiyyətləri).

## Dəstəklənən Kotlin xüsusiyyətləri

| Xüsusiyyət | Versiya |
|---|---|
| Context parameters: `context(logger: Logger) fun f()` | 2.2 |
| Köhnə context receivers `context(Logger)` → deprecation xəbərdarlığı | 2.2 |
| `when` guard şərtləri: `is Circle if r > 0 ->` | 2.2 |
| Multi-dollar interpolasiya: `$$"""{"x": "$${value}", "price": "$10"}"""` | 2.2 |
| Non-local `break`/`continue` lambda daxilində | 2.2 |
| Explicit backing fields: `val city: StateFlow<String>` + `field = MutableStateFlow("")` (elan olunduğu faylda property field-in tipindədir: `city.value = x`, `city.update { }`) | 2.3 |
| Nested type alias-lar | 2.3 |
| `data object`, `..<` (rangeUntil), `enum.entries` | 1.9 |
| Definitely non-nullable tiplər `T & Any`, `value class`, `fun interface`, `sealed interface` | 1.7+ |
| İç-içə blok şərhlər, raw string-lər, `` `backtick` `` identifikatorlar, unsigned literal-lar | - |

## İmkanlar

### Diaqnostika

Hər diaqnostikanın `source` sahəsi `kotlin`, sabit `code` sahəsi isə aşağıdakılardır.

| Kod | Ciddilik | Nümunə mesaj |
|---|---|---|
| `SYNTAX` | error (məs. köhnə context receivers üçün warning) | parse xətaları, balanssız mötərizələr |
| `UNUSED_IMPORT` | warning ("unnecessary" teqi) | `Unused import directive 'a.b.C'` |
| `DUPLICATE_IMPORT` | warning ("unnecessary" teqi) | `Duplicate import 'a.b.C'` |
| `REDECLARATION` | error | `Redeclaration: class Foo` (property-lər üçün `Conflicting declarations: ...`) |
| `REDECLARATION` (funksiyalar) | error | `Conflicting overloads: fun f(x: Int)` |
| `VAL_REASSIGNMENT` | error | `'val' cannot be reassigned.` |
| `UNUSED_VARIABLE` | warning ("unnecessary" teqi) | `Variable 'x' is never used` (dəyişənin, onu əhatə edən elanın və ya faylın üzərində `@Suppress("UNUSED_VARIABLE")` / `@Suppress("unused")` varsa bildirilmir) |
| `UNRESOLVED_REFERENCE` | error | `Unresolved reference 'foo'.` |
| `NAMED_PARAMETER_NOT_FOUND` | error | `Cannot find a parameter with this name: foo` |
| `TOO_MANY_ARGUMENTS` | error | `Too many arguments for 'fun f(a: Int)'` |
| `NO_VALUE_FOR_PARAMETER` | error | `No value passed for parameter 'b'` |
| `ARGUMENT_TYPE_MISMATCH` | error | `Argument type mismatch: actual type is 'String', but 'Int' was expected.` |
| `NULL_FOR_NONNULL_TYPE` | error | `Null can not be a value of a non-null type 'String'.` |
| `INITIALIZER_TYPE_MISMATCH` | error | `Initializer type mismatch: expected 'Int', actual 'String'.` (məs. `val x: Int = "abc"`) |
| `UNSAFE_CALL` | error | `Only safe (?.) or non-null asserted (!!.) calls are allowed on a nullable receiver of type 'String?'.` |

`UNRESOLVED_REFERENCE`, çağırış yoxlamaları və `UNSAFE_CALL` layihənin kitabxanalarını tələb edir; bax
[Asılılıqlar və kitabxanalar](#asılılıqlar-və-kitabxanalar). Onlarsız server yalnız kitabxanadan
asılı olmayan yoxlamaları verir (sintaksis, import-lar, redeclaration, `val` yenidən mənimsətmə,
istifadəsiz dəyişənlər, və yalnız böyük hərflə başlayan callee-lər üçün, məsələn konstruktorlar,
çağırış yoxlamaları). `.kts` skriptləri və kitabxana stub-ları üçün semantik yoxlamalar aparılmır.

### Redaktə imkanları

- **Hover**: siqnatura, çıxarılmış tip (`val v = Vm()` → `val v: Vm`), KDoc (`@param`, `@return` ...).
  Kitabxana simvolları üçün KDoc kitabxananın `-sources.jar` faylından oxunur (arxa planda yüklənir
  və indekslənir; hover kitabxananın sənəd indeksini ən çox 2 saniyə gözləyir, sonra sənədsiz
  göstərir).
- **Completion**: lokal scope, üzvlər (`.`-dan sonra, irsiyyət + extension-lar + smart cast), stdlib,
  açar sözlər, snippet-lər, başqa paketlərdən **avtomatik import**, `import`/`package` yolları,
  annotasiyalar. Trigger simvolları: `.` `:` `@` `$`.
- **Go to definition / declaration / type definition / implementation**
- **Find references**, **document highlight**, **rename** (string template-lərdə `$x` → `${newName}` daxil).
  Adın hansısa istifadəsi həll oluna bilmirsə (məsələn, tipi çıxarılmayan receiver üzərində üzv
  müraciəti), rename imtina edir və ilk belə yeri xətada göstərir: yalnız həll olunan istifadələri
  dəyişmək qalanlarını səssizcə sındırardı. Find references yalnız həll edə bildiyi istifadələri qaytarır.
- **Signature help** (overload-lar, aktiv parametr; `(` və `,` ilə işə düşür)
- **Call hierarchy** (`textDocument/prepareCallHierarchy`, gələn / gedən çağırışlar) funksiyalar və
  siniflər üçün. Gələn çağırışlar həll olunmuş istinadlardır, içində olduqları funksiya, konstruktor,
  `init` bloku, property və ya sinifə görə qruplaşdırılır; sinfin gələn çağırışları onun
  yaradılmalarıdır (`Foo(...)`, `::Foo`), tip kimi istifadələri yox. Gedən çağırışlar gövdədəki
  çağırışlar (və `::f` istinadları) — iç-içə lokal funksiya və siniflərin içindəkilər onların
  altında göstərilir. Find references kimi, receiver tipi çıxarılmayan çağırış siyahıya düşmür.
- **Type hierarchy** (`textDocument/prepareTypeHierarchy`, supertype / subtype-lar). Supertype
  yazıları elan olunduğu faylın nöqteyi-nəzərindən həll olunur (tam adlı `a.b.Base` tam adla
  uyğun gəlməlidir); layihə sinfi yalnız supertype yazısı məhz həmin elementə həll olunanda subtype
  sayılır, ona görə başqa paketdəki eyni adlı sinif qarışmır. Bundled builtin-lərin (`Any`,
  `Comparable`, ...) mənbə yeri olmadığı üçün göstərilmir.
- **Selection range** (seçimi genişlət / daralt): söz, ona qədər olan postfix çağırış zənciri, sonra
  bütün zəncir (`a.b.c(x).d`), string məzmunu və literalın özü, statement, hər mötərizənin məzmunu və
  mötərizə cütü, elanın siqnaturası və gövdəsi, elan (KDoc ilə birlikdə), sonda bütün fayl. Tam
  sintaktikdir, ona görə sınıq kodda da işləyir.
- **Document / workspace symbols**, **folding ranges**
- **Semantic tokens**: `full`, `full/delta` (əvvəlki nəticənin dəyişən orta hissəsini əvəz edən bir
  edit) və `range` (yalnız görünən sətirlər həll olunur, böyük fayllar sürətli qalır)
- **Inlay hints** (çıxarılmış tiplər)
- **Formatting** (sənəd və aralıq; raw string məzmununa toxunmur). Girinti Kotlin kodlaşdırma
  konvensiyalarına uyğundur: hər mötərizəyə bir səviyyə, davam sətirləri ifadənin başladığı sətirdən
  bir səviyyə içəri, property accessor-ları (`get()`, `private set`) öz property-sindən bir səviyyə
  içəri, şərh sətirləri ardınca gələn kodla bir sırada.
- **Code actions**: istifadəsiz import-u sil, `val` → `var`, `Import 'pkg.Name'`, Organize imports,
  istifadəsiz dəyişəni sil (`val x = f()` → `f()`; initializer-in yan təsirləri qalır; lokal `_`
  yeni Kotlin versiyası tələb etdiyi üçün `val _ = …` təklif olunmur)
- Incremental sənəd sinxronizasiyası (UTF-16 pozisiyalar), `.kt` və `.kts`
- **İzlənən fayllar**: dinamik qeydiyyatı dəstəkləyən klientlərdən `**/*.kt` və `**/*.kts`
  fayllarını (və qovluq silinmələrini) izləmək istənilir, beləliklə xarici dəyişikliklər
  (`git checkout`, generasiya olunmuş mənbələr, başqa redaktor) indeksi yeniləyir. Yaradılan və
  dəyişən fayllar yenidən yüklənir, ilkin skanın keçdiyi qovluqlarda olanlar istisna olmaqla
  (`build/` — `build/generated` xaric, gizli qovluqlar, ...); silinən qovluq altındakı bütün
  faylları indeksdən çıxarır. Açıq sənədlərdə həmişə redaktorun mətni qalır.

## Qurulum

```sh
git clone https://github.com/Azedevco/kun && cd kun
go build -o kotlin-lsp ./lsp/cmd/kotlin-lsp
# və ya
go install github.com/Azedevco/kun/lsp/cmd/kotlin-lsp@latest
```

Alınan `kotlin-lsp` binary-sini `PATH`-a qoyun. Testlər: `go test ./...`.

## Əmr sətri

```sh
kotlin-lsp                  # stdio üzərindən LSP (editorların işə saldığı rejim)
kotlin-lsp check src/ F.kt  # fayl/qovluqlar üçün diaqnostika (CI üçün)
kotlin-lsp fmt File.kt      # faylı yerində formatla (--indent N / --tabs; .editorconfig-ə əməl edir)
kotlin-lsp deps [DIR]       # Gradle layihəsinin kitabxanalarını həll et və yüklə
kotlin-lsp --version        # versiya və Kotlin dil səviyyəsi
kotlin-lsp --log /tmp/kls.log   # server rejimi: loqları fayla yaz (default: stderr)
kotlin-lsp --stdio          # editor uyğunluğu üçün qəbul edilir (yalnız stdio var)
```

### `check` (CI istifadəsi)

`kotlin-lsp check PATH...` fayl və qovluqları qəbul edir (qovluqlar rekursiv skan olunur;
`build/`, `.git/`, `.gradle/`, `.idea/`, `out/`, `node_modules/`, `.kotlin/`, `target/` və digər
nöqtə ilə başlayan qovluqlar atlanır, KSP/kapt çıxışı olan `build/generated` istisna olmaqla).
Hər diaqnostika stdout-a belə yazılır:

```
path/File.kt:12:5: error: Unresolved reference 'foo'. [UNRESOLVED_REFERENCE]
```

(yol iş qovluğuna görə nisbidir, sətir və sütun 1-dən başlayır, ciddilik `error`, `warning`, `info`
və ya `hint`).

- **Exit kodu**: *error* tapılmayıbsa `0` (warning-lər CI-ı sındırmır), ən azı bir error varsa `1`,
  yol oxuna bilmirsə `2`.
- İlk yol Gradle layihəsinin içindədirsə, `check` əvvəlcə kitabxanaları həll edir (lazım olsa keşə
  yükləyir, gedişat stderr-ə yazılır); beləliklə kitabxanadan asılı diaqnostikalar
  (`UNRESOLVED_REFERENCE`, çağırış yoxlamaları, `UNSAFE_CALL`) aktiv olur. CI-da `check` heç nə
  yükləməsin deyə bir dəfə `kotlin-lsp deps` işlədin (və keş qovluğunu CI keşinə qoyun, aşağıya bax).
- Gradle layihəsinin içində hansı yollar verilməsindən asılı olmayaraq bütün layihə indekslənir
  (digər modullar və source set-lər, `build/generated/**`), bildirilən isə yalnız verilən fayl və
  qovluqlardır: `check app/src/main` həmin fayllar üçün `check .` ilə eyni diaqnostikanı verir.
- İlk yol Gradle layihəsində deyilsə, `check` bunu stderr-ə yazır (o zaman kitabxanadan asılı
  yoxlamalar sönülüdür) və ondan üç səviyyəyə qədər aşağıda tapılan Gradle layihələrini sadalayır
  (məs. `apps/android`).

```sh
kotlin-lsp deps . && kotlin-lsp check .
```

### `fmt`

`kotlin-lsp fmt [--indent N | --tabs] File.kt...` faylları yerində yenidən yazır. Girinti vahidi
verilibsə `--indent N` (N boşluq) və ya `--tabs`, yoxdursa faylın `.editorconfig`-i (fayla uyğun
bölmələrdəki `indent_style`, `indent_size`, `tab_width`; `root = true` faylına qədər), o da yoxdursa
4 boşluqdur. Redaktorun `textDocument/formatting` sorğusu redaktorun göndərdiyi `FormattingOptions`-dan
istifadə edir. I/O xətasında və ya yanlış seçimdə exit kodu `2`.

### `deps`

`kotlin-lsp deps [DIR] [--offline] [--force|-f]` `DIR`-i (default: cari qovluq) əhatə edən Gradle
layihəsini tapır, kitabxanalarını Gradle və JVM olmadan həll edir, yükləyir və log-u, ardınca
classpath-dakı hər jar-ın lokal yolunu (hər sətirdə biri) çap edir. Exit kodu: uğurda `0`, həll
uğursuz olduqda `1`, `DIR` Gradle layihəsində deyilsə `2`.

Nəyi oxuyur və həll edir:

- ən xarici `settings.gradle(.kts)` (modul `include(...)` siyahısı, repozitoriyalar); settings faylı
  yoxdursa, ən yaxın `build.gradle(.kts)`
- hər modulun `build.gradle(.kts)` faylı: `implementation`/`api`/`compileOnly`/`runtimeOnly`
  (və `debugImplementation` kimi variant prefiksli) asılılıqlar; string yazılışı (`"g:a:v"`,
  `"g:a:$version"`), map yazılışı (`group = ..., name = ..., version = ...`), `kotlin("...")`
  qısayolları, `files(...)` / `fileTree(...)` lokal jar və aar-lar; `project(...)` asılılıqları
  atlanır (modul mənbələri birbaşa indekslənir)
- version catalog-lar: `gradle/libs.versions.toml` (`libs.xxx` və `libs.bundles.xxx`)
- `$property` / `${property}` versiyaları üçün `gradle.properties`
- BOM-lar: `platform(...)` / `enforcedPlatform(...)`
- repozitoriyalar: Google Maven və Maven Central həmişə istifadə olunur, üstəlik build fayllarındakı
  `maven { url ... }`
- tranzitiv asılılıqlar: Gradle module metadata (`.module` faylları, Android/JVM compile variantı
  seçilir), alınmadıqda POM-lar (parent və import-scope BOM birləşdirilməsi, property açılışı);
  ən yüksək versiya qalib gəlir; ayrı artefaktların xətaları loglanır, fatal deyil
- `.aar` arxivləri (`classes.jar` çıxarılır)
- Android layihələri: `compileSdk` üçün `android.jar` (build fayllarından və ya
  `build-logic`/`buildSrc`/convention plugin mənbəyindən oxunur; heç yerdə tapılmasa ən yeni
  platforma istifadə olunur). Lokal SDK-dan (`ANDROID_HOME`, `ANDROID_SDK_ROOT`, `~/Android/Sdk`,
  `~/Library/Android/sdk`) götürülür və ya Google-un SDK repozitoriyasından yüklənir.
- Kotlin Gradle plugin versiyası məlumdursa, Kotlin standart kitabxanası

Nəticə (classpath) layihə üzrə, build fayllarının hash-inə görə keşlənir. `--offline` yalnız keşdə
olan fayllardan istifadə edir; `--force` keşlənmiş classpath-ı nəzərə almır.

**Nə vaxt işlətməli**: adətən əllə heç vaxt; language server başlayanda eyni işi arxa planda görür.
`deps`-i CI-da ilk `check`-dən əvvəl, maşında keşi qızdırmaq üçün və ya kitabxanaların niyə həll
olunmadığını görmək üçün işlədin (log hər xətanı göstərir). Asılılıqları dəyişdikdən sonra yenidən
işlətmək də təhlükəsizdir: dəyişməmiş build faylları keşi təkrar istifadə edir.

## Asılılıqlar və kitabxanalar

Server başlayanda (və ilk Kotlin faylı açılanda) Gradle layihəsini axtarır və arxa planda
kitabxanalarını həll edir, yükləyir, indeksləyir. Keşlənmiş classpath dərhal istifadə olunur,
build faylları dəyişəndə yenilənir. `window/workDoneProgress` dəstəkləyən client-lər "Kotlin
libraries" başlıqlı `$/progress` hesabatı görür (Gradle build oxunur, yükləmə/indeksləmə mesajları,
sonda "N libraries indexed in X s"). Həll uğursuz olsa və keşdə heç nə yoxdursa,
`window/showMessage` xəbərdarlığı göndərilir.

Kitabxana sinifləri Kotlin deklarasiya stub-larına çevrilir (keşlənir) ki, completion, naviqasiya,
hover və yoxlamalar onları görsün. Hover sənədi üçün hər kitabxananın uyğun `-sources.jar` faylı
yüklənir (varsa; "dərc edilməyib" xatırlanır, repozitoriyadan təkrar soruşulmur) və KDoc/Javadoc
indekslənir.

Kitabxanalar yüklənənədək kitabxanadan asılı yoxlamalar söndürülüdür; redaktə imkanları workspace
mənbələri və daxili stdlib stub-ları ilə işləyir.

Heç cür əlçatan olmayan repozitoriya (host adı tapılmır, bağlantı rədd edilir və ya bütün təkrar
cəhdlərdə alınmır; məs. bağlanmış `maven.pkg.jetbrains.space`) ilk uğursuzluqdan sonra həllin
qalan hissəsində ötürülür, digər repozitoriyalar isə yenə soruşulur. Fayl yalnız hansısa
repozitoriya cavab verəndə "dərc edilməyib" kimi qeyd olunur; heç biri cavab verməyəndə (offline)
heç nə qeyd olunmur və növbəti online işləmədə yüklənir.

## Kotlin Multiplatform (KMP)

Modul build skripti multiplatform plaginini tətbiq edəndə (`kotlin("multiplatform")`,
`org.jetbrains.kotlin.multiplatform`, `alias(libs.plugins.kotlinMultiplatform)`, ...) və ya
`src/commonMain` olanda multiplatform sayılır. Kod `src/<set>/kotlin` qovluqlarındadır
(`commonMain`, `androidMain`, `iosMain`, `jvmMain`, `desktopMain`, `jsMain`, `wasmJsMain`,
`nativeMain`, `appleMain`, `iosArm64Main` kimi hədəf set-ləri və uyğun `*Test` set-ləri).

- **Source set görünməsi.** Set qrafı Kotlin-in default hierarchy template-indən, build skriptindəki
  hədəflərdən (`androidTarget()`, `jvm("desktop")`, `iosArm64()`, `js { }`, ...), `dependsOn` ilə
  yaradılan xüsusi set-lərdən (`val mobileMain by creating { dependsOn(commonMain.get()) }`,
  `iosMain.get().dependsOn(x)`, `getByName("x") { dependsOn(...) }`,
  `configure(listOf(iosMain, jvmMain)) { get().dependsOn(x) }`) və
  `applyHierarchyTemplate { group("x") { withJvm() } }`-dən qurulur. Set-dəki kod öz
  deklarasiyalarını və asılı olduğu set-lərinkini (tranzitiv) görür; test set-i həm də öz main
  set-ini və həmin asılılıqların test set-lərini görür. Beləliklə `commonMain` heç vaxt `androidMain`
  koduna resolve olunmur: go to definition, hover, completion və auto-import yalnız görünəni təklif
  edir, yalnız başqa platformanın set-ində elan olunmuş ad isə unresolved kimi göstərilir. Modullar
  arasında set-lər adla uyğunlaşır (`commonMain` asılılığın `commonMain`-ini görür; Android kodu
  asılılığın JVM variantını da istifadə edə bilər). KMP olmayan modul (Android tətbiqinin
  `src/main`-i) Android və ya JVM üçün kompilyasiya olunan set-ləri görür.
- **expect / actual.** `commonMain`-dəki istifadə `expect` deklarasiyasına, platform set-ində (hər
  ikisi görünəndə) həmin set-in `actual`-ına resolve olunur. `expect` deklarasiyasının adında go to
  definition onun `actual`-larını, `actual`-da isə `expect`-i göstərir; `expect` (və ya onun
  istifadəsi) üzərində `textDocument/implementation` actual-ları siyahılayır. Hover set-i və rolu
  göstərir (`expect` · actual: androidMain, iosMain). Çatışmayan actual-lar xəbər verilmir.
- **Platforma API-ləri.** Qeyri-JVM hədəf üçün də kompilyasiya olunan set-də (iOS və ya JS hədəfli
  modulun `commonMain`-i, `iosMain`, ...) `java.*`, `javax.*` və `android.*` görünmür: onların
  importu unresolved kimi göstərilir, completion və auto-import onları təklif etmir.
  `androidMain`/`jvmMain`-də (və yalnız JVM hədəflərinin paylaşdığı set-lərdə) adi qaydada resolve
  olunur.
- **Kitabxanalar.** Server asılılıqların JVM/Android variantlarını indeksləyir. Onlar JVM əsaslı
  set-lərin API-sini təsvir edir, `commonMain`-in API-si isə onların alt çoxluğudur. Yalnız başqa
  platformalar üçün kompilyasiya olunan set-də (`iosMain`, `jsMain`, `wasmJsMain`, `nativeMain`, ...)
  bu, həmin set-in API-si deyil (`platform.UIKit`, `kotlinx.cinterop`, ümumi siniflərin yalnız iOS
  üzvləri), ona görə kitabxanadan asılı yoxlamalar (unresolved, çağırışlar, unsafe call, opt-in,
  delegate) orada işləmir; sintaksis, importlar, redeclaration, `val` təyinatı və istifadə
  olunmayan dəyişənlər yoxlanılır.
- **Əmin olmayanda icazəli.** Asılılıqlarını server müəyyən edə bilmədiyi set (qeyri-adi build
  skripti, convention plugin) hər şeyi görür və hər yerdən görünür, kitabxanalarına etibar edilmir;
  hədəfləri bilinməyən modulda java.* API görünən qalır.

## Keş

| Nə | Harada |
|---|---|
| Keş kökü | `$KOTLIN_LSP_CACHE` təyin olunubsa o, əks halda `<os.UserCacheDir()>/kotlin-lsp` (Linux: `$XDG_CACHE_HOME/kotlin-lsp` və ya `~/.cache/kotlin-lsp`; macOS: `~/Library/Caches/kotlin-lsp`; Windows: `%LocalAppData%\kotlin-lsp`); istifadəçi keş qovluğu yoxdursa sistem temp qovluğu |
| Yüklənmiş artefaktlar | `<keş>/maven/` (jar, aar, POM, module metadata, sources jar) |
| Həll olunmuş classpath-lar | `<keş>/projects/*.json` |
| Generasiya olunmuş kitabxana stub-ları | `<keş>/stubs/` |
| `android.jar` yükləmələri | `<keş>/android/` |

`KOTLIN_LSP_CACHE` mühit dəyişəni ilə dəyişin (məs. CI keş cildinə qoymaq üçün). Təmizləmək üçün
qovluğu silin (`rm -rf ~/.cache/kotlin-lsp`); hər şey tələb olunduqca yenidən yaranır. Yalnız bir
layihəni yenidən həll etmək üçün: `kotlin-lsp deps --force DIR`.

## Editor konfiqurasiyası

### initializationOptions

| Açar | Tip | Default | Mənası |
|---|---|---|---|
| `dependencies` | boolean | `true` | Gradle layihəsinin kitabxanalarını həll et, yüklə və indeksləyir. `false` bunu söndürür (kitabxanaya əsaslanan diaqnostika, hover və completion olmur). |
| `offline` | boolean | `false` | Şəbəkəyə heç toxunma; yalnız keşdə olanlardan istifadə et (sources jar və `android.jar` daxil). |

Naməlum açarlar nəzərə alınmır.

### Neovim (0.11+)

```lua
vim.lsp.config('kotlin_go', {
  cmd = { 'kotlin-lsp' },
  filetypes = { 'kotlin' },
  root_markers = { 'settings.gradle.kts', 'settings.gradle', 'build.gradle.kts', '.git' },
  init_options = { dependencies = true },
})
vim.lsp.enable('kotlin_go')
```

### Helix (`languages.toml`)

```toml
[language-server.kotlin-go]
command = "kotlin-lsp"
config = { dependencies = true }

[[language]]
name = "kotlin"
language-servers = ["kotlin-go"]
```

Helix-də language-server `config` cədvəli LSP `initializationOptions` kimi göndərilir və server
`dependencies` açarını məhz oradan oxuyur, yəni bu konfiqurasiya düzgündür. `dependencies`-in
default-u onsuz da `true` olduğundan sətir məcburi deyil; kitabxana yüklənməsini söndürmək üçün
`config = { dependencies = false }` yazın.

### Zed (`settings.json`)

```json
{
  "lsp": {
    "kotlin-go": {
      "binary": { "path": "kotlin-lsp" },
      "initialization_options": { "dependencies": true }
    }
  },
  "languages": { "Kotlin": { "language_servers": ["kotlin-go"] } }
}
```

### VS Code

İstənilən generic LSP client extension-ı ilə, binary-yə yönəldin: `command: kotlin-lsp`,
`languageId: kotlin` (fayl nümunələri `**/*.kt`, `**/*.kts`); extension dəstəkləyirsə
`initializationOptions: { "dependencies": true }` də ötürün.

## Unresolved-reference yoxlaması necə qərar verir və məhdudiyyətləri

**Fəlsəfə.** Yoxlama heç vaxt yalançı pozitiv verməməlidir. Bu, Kotlin kompilyatoru deyil: tam tip
çıxarışı və overload resolution yoxdur. Ona görə ada yalnız indeksləşdirilmiş koddan *sübut edə*
bildikdə "heç nə bu adı daşıya bilməz" deyir, qalan bütün hallarda susur. Çatışmayan diaqnostika
məqbuldur; yanlış diaqnostika bagdır.

### İlkin şərtlər (əks halda yoxlama tamamilə söndürülür)

1. Layihənin kitabxanaları indekslənib və Kotlin standart kitabxanası onların arasındadır (Kotlin
   Gradle plugin versiyası məlumdursa belə olur). Arxa plan yüklənməsi bitənədək heç nə bildirilmir.
2. Fayl adi `.kt` faylıdır: `.kts` skripti və kitabxana stub-ı deyil.
3. **Import-lar həll olunmalıdır qapısı**: faylın hər `import`-u indeksin tanıdığı bir şeyi
   göstərməlidir (paket, sinif, top-level funksiya/property və ya sinif/obyektin üzvü). Star
   import-lar üçün paket məlum olmalıdır. Bir import belə həll olunmursa (classpath-da olmayan
   kitabxana, diskdə olmayan generasiya olunmuş kod), bütün fayl atlanır, çünki çatışmayan kod hər
   şeyi təmin edə bilər. Generasiya olunmuş kimi görünən adların import-ları (`R`, `BuildConfig`,
   `...Binding`, `Dagger...` və s.) həll olunmuş sayılır.

### Kvalifikasiyasız adlar (`foo`)

İlkin şərtlər (Kotlin stdlib indekslənib) ödənildikdə bildirilir. Platforma da indekslənir: Android
layihələri üçün `android.jar`, sadə JVM layihələri üçün quraşdırılmış JDK-nın `java.base` modulu
(`$JAVA_HOME/jmods` və ya `PATH`-dakı `java`-nın JDK-sı). İkisi də yoxdursa, daxili `java.lang` ad
siyahısı istifadə olunur və indekslənməmiş `java.*`/`javax.*` import edən fayllar buraxılır. Və:

- ad indeksin tanıdığı **heç bir yerdə** elan olunmayıb: workspace mənbələri, kitabxanalar, daxili
  builtin-lər, layihədəki `.java` fayllarının adları və `.proto` fayllarından generasiya olunan adlar
- soft keyword/modifier və ya gizli elan olunmuş ad deyil (`it`, `field`, `value`, `args`,
  `Companion`, `_`, `by`, `get`, `set` ...)
- generasiya olunmuş kod adı deyil: `R`, `BuildConfig`, `Res`, `Manifest`, və `Binding`, `_Impl`,
  `_Factory`, `_MembersInjector`, `Directions`, `Args` ilə bitən, `Dagger` və ya `Hilt_` ilə başlayan adlar
- import ilə gətirilməyib, alias import da daxil (`import a.B as C`)
- adi scope axtarışı ilə həll olunmur (lokallar, parametrlər, əhatə edən sinif üzvləri, gizli `this`,
  məlum lambda receiver-ləri)
- implicit receiver-i tam məlum olmayan lambda daxilində deyil (builder DSL-lər, naməlum tiplər üzərində
  `with`/`apply`): ad həmin receiver-in üzvü ola bilər
- annotasiya use-site target-i və ya label, callable reference (`::name`), adlandırılmış arqument və ya
  funksiya tipi parametr adı (`name:` / `name =`), modelləşdirilməmiş lambda parametri (`name ->`) deyil

### Üzvlər (`receiver.foo` / `receiver?.foo`)

Yalnız aşağıdakılar ödəndikdə bildirilir:

- receiver ifadəsi **dəqiqdir**: literal, `this` (məlum implicit receiver ilə), `x!!`, `(x as T)` və ya
  hər addımı tək məlum tipə həll olunan ad/çağırış zənciri (overload-lar nəticə tipində razılaşmalı,
  çıxarılmış dəyişən tipləri özləri dəqiq olmalı, generik qaytarmalar receiver/arqumentlərdən bağlanmalıdır).
  Başqa hər şey (`super`, `this@label`, `?:` kimi üst səviyyə operatorlu ifadələr, callable reference-lər,
  delegated property-lər, `vararg`-lar) qeyri-dəqiq sayılır
- receiver zənciri import alias-ından başlamır
- receiver sinfinin (sadə adı eyni olan hər sinif, type alias-lar izlənir) **hierarxiyası tam
  məlumdur**: hər supertype həll olunur, heç biri qismən builtin stub, `expect` və ya annotasiya sinfi,
  ya da enum entry gövdəsi deyil
- həmin adda heç bir üzv yoxdur (`equals`/`hashCode`/`toString`, enum `name`/`ordinal`/`entries`/`values`,
  data class `copy`/`componentN`, companion/static üzvlər, daxili elanlar daxil)
- həmin adda heç bir extension tətbiq oluna bilməz: receiver-i həmin tip, supertype, tip parametri və ya
  `Any` olan (və ya başa düşülməyən) hər extension, eləcə də həmin adda hər member extension
  (implicit receiver-lərdən asılı ola bilər) bildirişi susdurur
- dəyər eyni elan daxilində əvvəl `is`/`!is`/`as`/`as?`/`assertIs<T>` ilə yoxlanıbsa
  (`if (x !is T) return` ardınca gələnləri smart-cast edir), üzv həmin smart-cast tiplərində də
  olmamalıdır (və o tiplər məlum olmalıdır)
- tip onu yazan faylın gördüyü kimi axtarılır: üzvün elan olunmuş tipi (başqa fayldakı
  `List<Payout>`, tip arqumentləri daxil) həmin faylın paketi və import-ları ilə, keyfiyyətləndirilmiş
  tip (`Step.Waiting`, `okhttp3.Request.Builder`) seqment-seqment; nested class öz xarici class-ından
  kənarda, import edilməyibsə, eyni adlı top-level class kimi götürülmür
- Java class-larının statik üzvlərinə superclass-lardan və implement edilən interfeyslərdən gələnlər
  də daxildir (`FrameLayout.LayoutParams.WRAP_CONTENT`, `DatePickerDialog.BUTTON_POSITIVE`)
- nə ad, nə də receiver tipi generasiya olunmuş kimi görünmür (yuxarıya bax)

### Çağırışlar (`NAMED_PARAMETER_NOT_FOUND`, `TOO_MANY_ARGUMENTS`, `NO_VALUE_FOR_PARAMETER`)

Çağırış yalnız callee ola biləcək hər elan məlum olduqda və *heç bir* namizəd arqumentləri qəbul
etmədikdə mühakimə olunur. Namizəd çoxluğu workspace, kitabxanalar və builtin-lərdə həmin sadə adlı,
fayldan görünən (eyni paket, default import-lar, açıq/star import-lar) hər funksiya və konstruktor,
üstəlik extension və member extension-lardır. Aşağıdakı hallarda çağırış atlanır (mühakimə olunmur):

- faylda sintaksis xətası var, skriptdir, ya da həll olunmayan star import var; həll olunmayan
  import-dan gələn adların çağırışları atlanır
- həmin adlı property, parametr, lokal, obyekt və ya type alias `invoke` ilə çağırıla bilər
  (funksiya tipli dəyər)
- çağırış infix çağırış, callable reference, annotasiya, elan adı, `<`-dən sonra gəlir, ya da callee
  import alias-ıdır
- label-lı trailing lambda və ya növbəti sətirdə trailing lambda var, ya da arqument siyahısı etibarlı
  bölünə bilmir
- namizəd Java kitabxana metodudur: parametr adları etibarsızdır, ona görə adlandırılmış arqumentlər
  mühakimə olunmur və literal tipləri müqayisə edilmir
- namizəd `expect`-dir, siqnaturası naməlumdur, kvalifikasiyalı çağırışın receiver-i dəqiq deyil (üzvlərlə
  eyni qaydalar) və ya smart cast var
- callee generasiya olunmuş kimi görünən ad, tanınmış standart ad (`let`, `run`, `apply`, `to`, `lazy` ...),
  modifier və ya soft keyword-dür
- platforma jar-ı indekslənməyibsə: `java.lang` adları, `*Exception` və `*Error` konstruktorları
- standart kitabxana ümumiyyətlə indekslənməyibsə: böyük hərflə başlamayan hər callee və hər kvalifikasiyalı çağırış
- naməlum implicit receiver-li lambda daxilində (kvalifikasiyasız çağırışlar)

Literal uyğunsuzluqları (`ARGUMENT_TYPE_MISMATCH`, `NULL_FOR_NONNULL_TYPE`, `INITIALIZER_TYPE_MISMATCH`)
yalnız sadə literal-lar (ədədlər, string-lər, simvollar, boolean, `null`) elan olunmuş tipi məlum
skalyar tip və ya istifadəçi sinfi olan parametrə ötürüldükdə / property-yə mənimsədildikdə və çağırışı
qəbul edən *hər* namizəd literal-ı rədd etdikdə bildirilir.

### Təhlükəsiz olmayan çağırışlar (`UNSAFE_CALL`)

`x.foo` yalnız `x` **stabil** dəyər olduqda və onun elan olunmuş nullable tipi dəqiq olduqda bildirilir:
`val`, parametr, lambda parametri və ya çağırış nəticəsi; heç vaxt `var`, delegated property, `vararg`
və ya `for` dəyişəni. `val`-ın initializer-i özü dəqiq nullable olmalıdır (ona görə smart-cast edən
`val s: String? = "x"` atlanır). Əlavə olaraq:

- giriş `?.`, `!!`, `::` və ya `?:` olmayan zəncirdə adi `.` ilə olmalıdır
- ad receiver-in üzvü və ya extension-ı kimi mövcud olmalıdır (əks halda bu unresolved reference-dir,
  unsafe call deyil) və həmin adlı heç bir extension nullable receiver qəbul etməməlidir
  (`let`, `isNullOrEmpty`, `orEmpty` ...)
- **null-sübut evristikası (smart cast-lar)**: istifadədən əvvəl eyni funksiyada hər hansı *mətn* əlaməti
  bildirişi susdurur: istənilən mövqedə `x == null`, `x != null` (həmçinin `===`, `!==`),
  `x is`/`!is`/`as`/`as?`, `x!!`, `x ?:`, `x?.`, `requireNotNull(x)`/`checkNotNull(x)`/`require`/`check`/`assert`,
  `x.isNullOrEmpty()`/`isNullOrBlank()`, ya da `when (x)`. Axın analizi aparmır: `if (x == null) return`
  ardınca istifadələr (düzgün olaraq) susur, eyni adın əlaqəsiz əvvəlki müqayisəsi də susdurur.
- axın analizi bunu dəqiqləşdirir: `when (x?.p) { "k" -> x.q }` (null olmayan sabit budaq, ya da
  `null ->`-dan sonrakı istənilən budaq) və `if (x?.p == "k")` `x`-i smart-cast edir; literal olmayan
  sabitlə müqayisə olunan budaq (`Intent.ACTION_VIEW ->`) naməlum sayılır (susur); `val v = x?.…`-dan
  sonra `x`-in istifadələri susur (Kotlin 2 `v != null`-u `x`-ə ötürür)
- faylın import-ları həll olunmalıdır (yuxarıdakı qapı) və kitabxanalar indekslənməlidir, çünki
  kitabxana funksiyalarının nullability-si oradan gəlir

### Məlum məhdudiyyətlər

- **Diskdə olmayan generasiya olunmuş kod**: KSP, kapt, Dagger/Hilt, Room, data/view binding,
  navigation Safe Args, `R`/`BuildConfig`, Compose resources, protobuf. Yoxlayıcı tanınmış generasiya
  adı nümunələrini "ola bilər" sayır, varsa `build/generated/**` yükləyir, `.java` fayllarındakı
  adları indeksləyir və `.proto` fayllarından adlar çıxarır, lakin kod generatorunun istehsal etdiyi
  qalan hər şey görünməzdir. Fayl belə bir şeyi import edirsə, import qapısı faylı atlayır; yalnız
  import etmədən *istifadə* edirsə, bildirilə bilər.
- **Çatışmayan kitabxanalar**: `deps`-in tapa bilmədiyi asılılıqlar (kredensial tələb edən özəl
  repozitoriyalar, asılılıq əlavə edən Gradle/convention plugin-ləri, hesablanan koordinatlar kimi
  parse olunmayan yazılışlar) indeksdə yoxdur. Import qapısı onlardan import edən faylları atlayır,
  lakin onları yalnız tranzitiv tip vasitəsilə istifadə edən fayl yenə də təsirlənə bilər.
- **Asılılıq həlli təxminidir**: konfliktdə ən yüksək versiyanı götürür; Gradle-ın tam konflikt həllini,
  constraint-ləri, exclusion-ları və Android/JVM compile evristikasından kənar variant seçimini modelləşdirmir.
- **Tip çıxarışı evristikdir**: yuxarıdakı mətn smart-cast sübutundan başqa axın tipləşdirməsi yoxdur,
  arqument tiplərinə görə overload resolution yoxdur, məlum funksiya tiplərindən kənar generik lambda
  çıxarışı yoxdur. Qeyri-dəqiq susmaq deməkdir, yəni əhatə azalır, yalançı pozitiv yaranmır.
- `.kts` skriptləri semantik diaqnostika almır; Gradle DSL modelləşdirilməyib.
- Workspace-in yalnız ilk 20 000 Kotlin faylı indekslənir.

## Performans

`kotlin-lsp check .` (isti keş, kitabxanalar əvvəlcədən yüklənib, 4 nüvə), divar saatı vaxtı:

| Layihə | Kotlin faylı | Vaxt |
|---|---|---|
| Android tətbiqi (`oxu`) | 23 | ~0.8 s |
| Now in Android | 310 | ~5.3-5.6 s |

Bura keşlənmiş classpath-ın oxunması və kitabxana stub-larının yüklənməsi daxildir; kiçik layihələrdə
vaxtın çoxu budur. Yalnız sintaksis parse-ı böyük kod bazalarında xeyli sürətlidir:
kotlinx.coroutines + kotlinx.serialization (1727 fayl) 0 yalançı sintaksis xətası ilə təxminən 1.4 saniyəyə parse olunur.

## Arxitektura

```
cmd/kotlin-lsp      giriş nöqtəsi, CLI
server              açıq Go paketi: başqa proqramlar üçün CLI, formatlama və yoxlama
internal/jsonrpc    Content-Length framing, JSON-RPC 2.0
internal/text       sənədlər, UTF-16 ↔ byte offset, incremental dəyişikliklər
internal/kotlin     lexer (string template rejimləri), dözümlü recursive-descent parser, AST
internal/analysis   workspace indeksi, scope-lara görə ad həlli, tip çıxarışı, stdlib stub-ları (builtins.kt),
                    unresolved/çağırış/null-safety yoxlamaları
internal/deps       Gradle build oxunması, Maven/Google repozitoriya yükləməsi, asılılıq həlli, keş
internal/classfile  class fayl oxuyucusu
internal/library    kitabxana jar-ları üçün Kotlin stub generasiyası
internal/kdoc       sources jar-lardan KDoc/Javadoc çıxarılması
internal/lsp        server, diaqnostika, completion, semantic tokens, formatter, code actions
```

Parser xətaya dözümlüdür: redaktə zamanı yarımçıq kod daim parse olunur. Test dəsti real faylın
**hər prefiksini** parse edir (panic/sonsuz dövr yoxdur).

### Başqa Go proqramına qoşmaq

`internal/` altındakı paketləri başqa modullar import edə bilməz, `server` paketini isə bilər:

```go
import "github.com/Azedevco/kun/lsp/server"

// kotlin-lsp binarının etdiyi hər şey: stdio üzərindən LSP, check, fmt, deps, --version ...
os.Exit(server.Main("kotlin-lsp", os.Args[1:], os.Stdin, os.Stdout, os.Stderr))

formatted := server.Format(path, src)               // .editorconfig-ə əməl edir
diagnostics, err := server.Check([]string{dir}, nil) // `kotlin-lsp check dir` ilə eyni nəticə
```

## Məhdudiyyətlər (xülasə)

Bu, tam tip yoxlayıcı (kotlinc/K2) deyil. Tip çıxarışı evristikdir və diaqnostikalar qəsdən
mühafizəkardır (yuxarıya bax).

## Test

```sh
go test ./...
```
