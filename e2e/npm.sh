. "$(dirname "$0")/common.sh"; start npm
echo '{"name":"live","version":"1.0.0","dependencies":{"is-odd":"3.0.1","@sindresorhus/is":"7.0.1"}}' > $H/work/live/package.json
echo '{"name":"old","version":"1.0.0","dependencies":{"lodash":"4.17.21","typescript":"5.6.3"}}' > $H/work/old/package.json
q="--no-fund --no-audit --loglevel=error"
for p in live old; do cd $H/work/$p; r npm install $q; done; mv $H/work/old $H/away
r $AC list node; limit node 300KB; sleep 1; r $AC trim
cd $H/work/live; rm -rf node_modules; check ok "npm live installs offline" r npm ci --offline $q
cd $H/away; rm -rf node_modules; check fail "npm old is really gone" r npm ci --offline $q; check ok "npm old downloads again" r npm ci $q
check ok "npm cache verify" r npm cache verify; cat $H/out
