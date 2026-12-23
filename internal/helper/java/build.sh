#!/bin/sh
# Rebuilds ../helper.jar. Needs a JDK 17+ and the jars the helper is compiled against; they
# are taken from the Gradle cache of any Android project that was built on this machine.
# The helper itself runs with the jars of the project it serves.
#
#   ./build.sh [BUILDER_OR_R8_JAR KOTLIN_COMPILER_EMBEDDABLE_JAR KOTLIN_STDLIB_JAR]
set -eu
cd "$(dirname "$0")"
newest() { find "${GRADLE_USER_HOME:-$HOME/.gradle}/caches/modules-2/files-2.1/$1" -name "$2" 2>/dev/null | sort -V | tail -1; }
r8=${1:-$(newest com.android.tools.build/builder 'builder-[0-9]*[0-9].jar')}
kotlin=${2:-$(newest org.jetbrains.kotlin/kotlin-compiler-embeddable/2.2.10 'kotlin-compiler-embeddable-2.2.10.jar')}
stdlib=${3:-$(newest org.jetbrains.kotlin/kotlin-stdlib 'kotlin-stdlib-[0-9]*[0-9].jar')}
[ -f "$r8" ] && [ -f "$kotlin" ] && [ -f "$stdlib" ] || { echo "pass the three jars" >&2; exit 1; }
out=$(mktemp -d)
trap 'rm -rf "$out"' EXIT
javac --release 17 -Xlint:all,-deprecation -g:source,lines -cp "$r8:$kotlin:$stdlib" -d "$out" KunHelper.java Literals.java
# a test compares this with the source, so that the jar cannot be forgotten
cat KunHelper.java Literals.java | sha256sum | cut -d' ' -f1 >"$out/source.sha256"
# fixed times: the same source gives the same jar
jar --create --file ../helper.jar --date=2000-01-01T00:00:00Z --no-manifest -C "$out" .
