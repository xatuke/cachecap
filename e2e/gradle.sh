. "$(dirname "$0")/common.sh"; start gradle
# Needs Java (JAVA_HOME) and an unpacked Gradle (GRADLE, the path of bin/gradle).
g() { r env JAVA_HOME="$JAVA_HOME" GRADLE_USER_HOME=$H/.gradle sh "$GRADLE" --no-daemon -q "$@"; }; ac() { r env GRADLE_USER_HOME=$H/.gradle $AC "$@"; }
for p in "old org.apache.commons:commons-collections4:4.4" "live org.apache.commons:commons-lang3:3.17.0"; do set -- $p; echo "rootProject.name='$1'" > $H/work/$1/settings.gradle; cat > $H/work/$1/build.gradle <<X
import org.gradle.api.artifacts.transform.*
abstract class SizeOf implements TransformAction<TransformParameters.None> {
  @InputArtifact abstract Provider<FileSystemLocation> getInputArtifact()
  void transform(TransformOutputs outputs) { def i = inputArtifact.get().asFile; outputs.file(i.name + '.size').text = i.length().toString() }
}
def at = Attribute.of('artifactType', String)
repositories { mavenCentral() }
configurations { c }
dependencies { registerTransform(SizeOf) { from.attribute(at, 'jar'); to.attribute(at, 'size') }
  c '$2' }
tasks.register('show') { def f = configurations.c.incoming.artifactView { attributes { attribute(at, 'size') } }.files; doLast { f.each { println it.name + ' ' + it.text } } }
X
cd $H/work/$1; g show; [ $1 = old ] && find $H/.gradle/caches/modules-2/files-2.1 $H/.gradle/caches/*/transforms -exec touch -t 202601010000 {} +; done; mv $H/work/old $H/away
ac list java; limit java $(( $(du -sk $H/.gradle/caches/modules-2 | cut -f1) * 1024 - 300000 ))B; sleep 1; ac trim --force
cd $H/work/live; check ok "gradle live offline" g --offline show; cd $H/away; check fail "gradle old is really gone" g --offline show; check ok "gradle old downloads again" g show
limit java 1KB; sleep 1; ac trim --force | grep Freed; limit java 1KB builds; ac trim --force | grep Freed
cd $H/work/live; check ok "gradle live after emptying" g show; cat $H/out; cd $H/away; check ok "gradle old after emptying" g show
(exec -a "java org.gradle.launcher.daemon.bootstrap.GradleDaemon" sleep 20) & sleep 1; check ok "gradle daemon respected" sh -c "env -i HOME=$H GRADLE_USER_HOME=$H/.gradle PATH=/usr/bin:/bin $AC trim | grep 'Skipped Gradle'"; kill $!
