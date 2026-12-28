. "$(dirname "$0")/common.sh"; start cargo; cd $H/work; rmdir live old; r cargo new -q --vcs none live; r cargo new -q --vcs none old
(cd live; r cargo add -q itoa@1; r cargo build -q); (cd old; r cargo add -q regex@1; r cargo build -q); mv old $H/away
r $AC; r $AC list rust; limit rust 700KB; sleep 1; r $AC trim --force; ls $H/.cargo/registry/src/*/
cd $H/work/live; rm -rf target; check ok "cargo live builds offline" r cargo build --offline
cd $H/away; rm -rf target; check fail "cargo old is really gone" r cargo build --offline; check ok "cargo old downloads again" r cargo build
limit rust 100KB; $PY -I - "$H/.cargo/.package-cache" "$AC" "$H" <<'X'
import fcntl,subprocess,sys
f=open(sys.argv[1],"a"); fcntl.flock(f,fcntl.LOCK_EX)
o=subprocess.run([sys.argv[2],"trim","--force"],env={"HOME":sys.argv[3],"PATH":"/usr/bin:/bin"},capture_output=True,text=True).stdout
print("PASS cargo lock respected" if "Skipped Cargo crates" in o and "Freed 0 B" in o else "WRONG lock\n"+o)
X
