# Shared by the tests: a throwaway home folder ($H) with a live project and an old one.
NODE=$(dirname "$(command -v node)"); GO=$(dirname "$(command -v go)"); RUST=$(dirname "$(rustup which cargo 2>/dev/null)")
PY=$(python3 -c 'import sys; print(sys.executable)')
start() { H=$(mktemp -d "$TMP/$1-XXXX"); mkdir -p "$H/work/live" "$H/work/old" "$H/.config/cachecap"; }
r() { env -i HOME="$H" PATH="$RUST:$NODE:$GO:/usr/bin:/bin:/usr/sbin" "$@"; }
# limit <language> <size> [builds]: sets that one limit and no other
limit() { printf 'keep_recent = "0h"\nprojects = ["~/work"]\n[%s]\n%s = "%s"\n' "${3:-downloads}" "$1" "$2" > "$H/.config/cachecap/config.toml"; }
# check ok|fail "what" command...
check() { local want=$1 what=$2; shift 2; if "$@" >"$H/out" 2>&1; then got=ok; else got=fail; fi; if [ $got = $want ]; then echo "PASS $what"; else echo "WRONG $what (got $got)"; tail -5 "$H/out"; fi; }
