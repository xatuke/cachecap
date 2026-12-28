. "$(dirname "$0")/common.sh"; start bun; r $B --version
echo '{"name":"live","dependencies":{"is-odd":"3.0.1","@sindresorhus/is":"7.0.1"}}' > $H/work/live/package.json; echo '{"name":"old","dependencies":{"typescript":"5.6.3"}}' > $H/work/old/package.json
for p in live old; do cd $H/work/$p; r $B install --silent; done; mv $H/work/old $H/away
ls $H/.bun/install/cache | head; r $AC list node; limit node 2MB; sleep 1; r $AC trim
dead="env HTTPS_PROXY=http://127.0.0.1:9 HTTP_PROXY=http://127.0.0.1:9"
cd $H/work/live; rm -rf node_modules; check ok "bun live installs offline" r $dead $B install; check ok "bun live works" r node -e 'require("is-odd")(3)'
cd $H/away; rm -rf node_modules; check fail "bun old is really gone" r $dead $B install; check ok "bun old downloads again" r $B install
