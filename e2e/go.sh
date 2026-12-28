. "$(dirname "$0")/common.sh"; start go
cat > $H/work/live/main.go <<'X'
package main
import ("fmt";"github.com/google/uuid")
func main(){ fmt.Println(uuid.Nil) }
X
cat > $H/work/old/main.go <<'X'
package main
import ("github.com/BurntSushi/toml";"github.com/fatih/color")
func main(){ var v any; toml.Decode("", &v); color.Red("old ok") }
X
for p in live old; do cd $H/work/$p; r go mod init $p 2>/dev/null; r go mod tidy 2>/dev/null; r go build -o x .; done
mv $H/work/old $H/away; r $AC; r $AC list go
echo "mod cache KB: $(du -sk $H/go/pkg/mod | cut -f1)"; rm -rf $H/Library/Caches/go-build; limit go 900KB; sleep 1; r $AC trim --force
ls $H/go/pkg/mod/github.com
cd $H/work/live; check ok "go live builds offline" r env GOPROXY=off GOFLAGS=-mod=mod go build -o x .
cd $H/away; check fail "go old is really gone" r env GOPROXY=off go build -o x .; check ok "go old downloads again" r go build -o x .; check ok "go mod verify" r go mod verify
limit go 30MB builds; sleep 1; r $AC trim --force; check ok "go builds after a build-cache trim" r go build -a -o x .; ls -a $H/go/pkg/mod | grep trash
