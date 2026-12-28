. "$(dirname "$0")/common.sh"; start pip
echo 'idna==3.10' > $H/work/live/requirements.txt; pip() { r $PY -m pip install --disable-pip-version-check "$@"; }
r $PY -m venv --without-pip $H/work/live/.venv; pip -q --target $H/work/live/.venv/lib/python3.14/site-packages idna==3.10 certifi==2025.1.31; pip -q --target $H/t1 Pygments==2.18.0
r $AC list python; limit python 500KB; sleep 1; r $AC trim
pip --target $H/t2 idna==3.10 certifi==2025.1.31 > $H/live 2>&1; pip --target $H/t3 Pygments==2.18.0 > $H/old-log 2>&1
check ok "pip live comes from the cache" test "$(grep -c 'Using cached .*whl (' $H/live)" = 2; check ok "pip live works" r env PYTHONPATH=$H/t2 $PY -c 'import idna, certifi'
check fail "pip old is really gone" grep -q 'Using cached .*whl (' $H/old-log; check ok "pip old downloads again" r env PYTHONPATH=$H/t3 $PY -c 'import pygments.lexers'
