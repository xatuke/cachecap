. "$(dirname "$0")/common.sh"; start projects; cd $H/work; rmdir live old
# Build folders inside projects: Cargo's and Swift's, each in a repository that ignores them.
make() { r cargo new -q $1; (cd $1; r cargo build -q); mkdir $1-swift; (cd $1-swift; r git init -q; r swift package init --type executable --name app >/dev/null; r swift build >/dev/null 2>&1); }
make live & make old & wait
r cargo new -q kept; (cd kept; r cargo build -q; echo > .gitignore) # git would show this one, so it's not ours to delete
for p in old/target old-swift/.build kept/target; do find $p -exec touch -h -t 202601010000 {} +; done
r $AC list rust; r $AC list swift; before=$(cd old && find . -path ./target -prune -o -path ./.git -prune -o -type f -print | sort | xargs cat | shasum)
one() { echo $(( $(du -sk $1 | cut -f1) * 1300 ))B; }
limit rust $(one live/target) builds; sleep 1; r $AC trim --force; limit swift $(one live-swift/.build) builds; r $AC trim --force
check ok "projects live builds stay" test -x live/target/debug/live -a -d live-swift/.build/debug
check ok "projects old builds are gone" test ! -e old/target -a ! -e old-swift/.build
check ok "projects source is untouched" test "$before" = "$(cd old && find . -path ./.git -prune -o -type f -print | sort | xargs cat | shasum)"
check ok "projects unignored folder stays" test -x kept/target/debug/kept; limit rust 1KB builds; r $AC trim --force > /dev/null; check ok "projects unignored folder still stays" test -x kept/target/debug/kept
check ok "projects no trash left" test -z "$(find . -name '.cachecap-trash*')"
cd $H/work/old; check ok "projects old Cargo build works again" r cargo run -q --offline; cd ../old-swift; check ok "projects old Swift build works again" r swift build
cd ../live; echo 'fn main() { std::thread::sleep(std::time::Duration::from_secs(20)) }' > src/main.rs; r cargo build -q --offline; ./target/debug/live & sleep 1; limit rust 1KB builds; r $AC trim --force; check ok "projects running program's build stays" test -x target/debug/live; kill $!
