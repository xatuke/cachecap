. "$(dirname "$0")/common.sh"; start uv; echo '[project]
name = "live"
version = "1"' > $H/work/live/pyproject.toml
inst() { v=$1; shift; [ -d $v ] || r $UV -q venv -p $PY $v; r env VIRTUAL_ENV=$v $UV pip install "$@"; }
inst $H/work/live/.venv -q idna==3.10 certifi==2025.1.31; inst $H/e1 -q Pygments==2.18.0; r $UV tool run -q -p $PY pycowsay hi >/dev/null
r $AC; r $AC list python; echo "KB before $(du -sk $H/.cache/uv | cut -f1)"; limit python 1300KB; sleep 1; r $AC trim; echo "KB after $(du -sk $H/.cache/uv | cut -f1)"
check ok "uv live env intact" $H/work/live/.venv/bin/python -c 'import idna, certifi; print(certifi.where())'
check ok "uv live offline" inst $H/e2 --offline idna==3.10 certifi==2025.1.31; check fail "uv old is really gone" inst $H/e3 --offline Pygments==2.18.0; check ok "uv old downloads again" inst $H/e3 Pygments==2.18.0
check ok "uv old works" $H/e3/bin/python -c 'import pygments.lexers'; check ok "uvx works again" r $UV tool run -p $PY pycowsay hi; check ok "uv cache prune" r $UV cache prune
