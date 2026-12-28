#!/bin/bash
# Runs every test at once; needs the internet. Set UV and BUN to the programs'
# paths to use yours; otherwise they are downloaded with pip and npm. Gradle is
# tested when JAVA_HOME and GRADLE (the path of bin/gradle) are set.
cd "$(dirname "$0")" || exit 1
export TMP; TMP=$(mktemp -d); export AC=$TMP/cachecap
(cd .. && go build -o "$AC" .) || exit 1
[ -z "$UV" ] && python3 -m venv "$TMP/uv" && "$TMP/uv/bin/pip" -q install --disable-pip-version-check uv &
[ -z "$BUN" ] && mkdir "$TMP/bun" && (cd "$TMP/bun" && npm install --loglevel=error --no-fund --no-audit bun) &
wait
export UV=${UV:-$TMP/uv/bin/uv}; export B=${BUN:-$TMP/bun/node_modules/.bin/bun}
"$UV" --version && "$B" --version || { echo "Could not download uv and Bun, so nothing was tested."; exit 1; }
tests="go npm cargo pip uv bun projects"; want=37
if [ -n "$JAVA_HOME" ] && [ -n "$GRADLE" ]; then tests="$tests gradle"; want=43; else echo "Skipping Gradle: set JAVA_HOME and GRADLE to test it."; fi
for t in $tests; do bash $t.sh > "$TMP/$t.log" 2>&1 & done; wait
grep -hE '^(PASS|WRONG)' "$TMP"/*.log
passed=$(cat "$TMP"/*.log | grep -c '^PASS')
if grep -q '^WRONG' "$TMP"/*.log || [ "$passed" -lt $want ]; then echo "Failed: $passed of $want passed; logs are in $TMP"; exit 1; fi
echo "All $passed passed."
chmod -R u+w "$TMP" && rm -r "$TMP"
