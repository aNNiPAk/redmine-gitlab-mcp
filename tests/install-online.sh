#!/usr/bin/env bash
set -euo pipefail

root=$(mktemp -d)
trap 'rm -rf -- "$root"' EXIT
export installer
installer=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/.." && pwd)/install-online.sh
export fixture=$root/fixture
export HOME="$root/Home с пробелами"
export REDMINE_URL='https://redmine.example.test'
export GITLAB_URL='https://gitlab.example.test'
export GITLAB_PROJECT='team/a"b\c'
export REDMINE_API_KEY='fixture-redmine-secret'
export GITLAB_TOKEN='fixture-gitlab-secret'
unset XDG_CONFIG_HOME XDG_DATA_HOME COPILOT_HOME PI_CODING_AGENT_DIR
mkdir -p "$fixture/package" "$root/bin" "$HOME"
export PATH="$root/bin:$PATH"
export test_mode=ok
export fixture_tag=v1.1.1
app=redmine-gitlab-mcp
package=$app-linux-amd64.tar.gz
install=$HOME/.local/share/$app
binary=$install/$app
config=$install/config.local.json
launcher=$HOME/.local/bin/$app

cat >"$root/bin/curl" <<'STUB'
#!/usr/bin/env bash
set -eu
destination=''
while (($#)); do
    case "$1" in
        --output) destination=$2; shift ;;
        --proto|--proto-redir) [[ $2 == '=https' ]]; shift ;;
        --connect-timeout|--max-time|--dump-header) shift ;;
        https://*) url=$1 ;;
    esac
    shift
done
base=https://github.com/aNNiPAk/redmine-gitlab-mcp/releases
printf '%s\n' "$url" >>"$fixture/requests"
case "$url" in
    "$base/latest") printf 'HTTP/1.1 302 Found\r\nLocation: %s/tag/%s\r\n\r\n' "$base" "$fixture_tag" ;;
    "$base/download/$fixture_tag/redmine-gitlab-mcp-linux-amd64.tar.gz")
        if [[ $test_mode == http ]]; then exit 22; fi
        if [[ $test_mode == interrupted ]]; then printf 'partial' >"$destination"; exit 18; fi
        cp -- "$fixture/redmine-gitlab-mcp-linux-amd64.tar.gz" "$destination"
        ;;
    "$base/download/$fixture_tag/SHA256SUMS")
        if [[ $test_mode == bad-hash ]]; then
            printf '%064d  redmine-gitlab-mcp-linux-amd64.tar.gz\n' 0 >"$destination"
        else
            cp -- "$fixture/SHA256SUMS" "$destination"
        fi
        ;;
    *) exit 99 ;;
esac
STUB
cat >"$root/bin/mv" <<'STUB'
#!/usr/bin/env bash
set -eu
if [[ $test_mode == client-write && ${!#} == */mcp-config.json ]]; then
    exit 1
fi
exec /usr/bin/mv "$@"
STUB
chmod +x "$root/bin/"*

package_fixture() {
    local version=$1
    printf '#!/usr/bin/env bash\nprintf "%%s\\n" %q\n' "$version" >"$fixture/package/$app"
    printf 'Release documentation\n' >"$fixture/package/README.md"
    tar -czf "$fixture/$package" -C "$fixture/package" "$app" README.md
    (cd "$fixture" && sha256sum "$package" >SHA256SUMS)
}

run() { cat "$installer" | bash -s -- --non-interactive "$@" >"$root/out" 2>"$root/err"; }
reject() {
    if run "$@"; then printf 'Expected failure for %s\n' "$test_mode" >&2; exit 1; fi
}

package_fixture 1.1.1
if cat "$installer" | setsid bash >"$root/out" 2>"$root/err"; then
    printf 'Expected missing terminal error\n' >&2
    exit 1
fi
grep -q 'No terminal' "$root/err"
[[ ! -e $install ]]

for test_mode in bad-hash http interrupted; do
    reject --client manual
    [[ ! -e $install && ! -e $launcher ]]
done
test_mode=ok
tar -czf "$fixture/$package" --transform="s,^README.md$,../outside," -C "$fixture/package" "$app" README.md
(cd "$fixture" && sha256sum "$package" >SHA256SUMS)
reject --client manual
grep -q 'must contain only' "$root/err"
[[ ! -e $install && ! -e $root/outside ]]
rm -f -- "$fixture/package/README.md"
ln -s /etc/passwd "$fixture/package/README.md"
tar -czf "$fixture/$package" -C "$fixture/package" "$app" README.md
(cd "$fixture" && sha256sum "$package" >SHA256SUMS)
reject --client manual
grep -q 'non-regular' "$root/err"
[[ ! -e $install ]]
rm -f -- "$fixture/package/README.md"
package_fixture 0.0.0
reject --client manual
grep -q 'does not match the release tag' "$root/err"
package_fixture 1.1.1
(cd "$fixture" && sha256sum "$package" "$package" >SHA256SUMS)
reject --client manual
grep -q 'exactly one checksum' "$root/err"
package_fixture 1.1.1

mkdir -p "$HOME/.copilot"
client=$HOME/.copilot/mcp-config.json
printf '%s\n' '{"mcpServers":{"other":{"command":"old","args":[]}},"int":9007199254740993,"text":"https://example.test/a//b"}' >"$client"
: >"$fixture/requests"
run --client copilot
[[ $("$launcher" --version) == 1.1.1 ]]
[[ $(stat -c '%a' "$config") == 600 ]]
grep -Fq '"other":{"command":"old","args":[]}' "$client"
grep -Fq '"int":9007199254740993' "$client"
grep -Fq "$install/$app" "$client"
grep -Fq 'team/a\"b\\c' "$config"
! grep -q 'fixture-.*-secret' "$config" "$root/out" "$root/err"
printf 'https://github.com/aNNiPAk/redmine-gitlab-mcp/releases/%s\n' \
    latest "download/v1.1.1/$package" download/v1.1.1/SHA256SUMS >"$root/expected"
cmp "$root/expected" "$fixture/requests"

printf '%s\n' '{"redmineApiKey":"fixture-existing-secret","extra":true}' >"$config"
cp -- "$config" "$root/original-config"
run --client copilot
cmp "$root/original-config" "$config"
[[ $(grep -o "$app\"" "$client" | wc -l) == 2 ]] # Entry key and absolute command.
grep -Fq '"other":{"command":"old","args":[]}' "$client"
! grep -q 'fixture-existing-secret' "$root/out" "$root/err"

cp -- "$client" "$root/original-client"
cp -- "$binary" "$root/original-binary"
printf '\n# changed executable\n' >>"$fixture/package/$app"
tar -czf "$fixture/$package" -C "$fixture/package" "$app" README.md
(cd "$fixture" && sha256sum "$package" >SHA256SUMS)
test_mode=client-write
reject --client copilot
test_mode=ok
cmp "$root/original-config" "$config"
cmp "$root/original-client" "$client"
cmp "$root/original-binary" "$binary"

for opencode_version in 1 2; do
    mkdir -p "$HOME/.config/opencode"
    client=$HOME/.config/opencode/opencode.json
    if [[ $opencode_version == 2 ]]; then
        printf '%s\n' '{"mcp":{"servers":{"local":{"command":["other"]}}}}' >"$client"
    else
        printf '%s\n' '{"mcp":{"local":{"command":["other"]}}}' >"$client"
    fi
    run --client opencode --opencode-version "$opencode_version"
    grep -Fq '"local":{"command":["other"]}' "$client"
    grep -Fq "\"type\":\"local\",\"command\":[\"$binary\"]" "$client"
done
for target in pi zed; do
    run --client "$target"
    case "$target" in
        pi) client=$HOME/.pi/agent/mcp.json; key=mcpServers ;;
        zed) client=$HOME/.config/zed/settings.json; key=context_servers ;;
    esac
    grep -Fq "\"$key\":{\"$app\":{\"command\":\"$binary\",\"args\":[]}}" "$client"
done
printf '{\n// preserve me\n"other":true,\n}\n' >"$client"
cp -- "$client" "$root/jsonc"
run --client zed
cmp "$root/jsonc" "$client"
grep -q 'Register the server manually' "$root/err"

export HOME="$root/Interactive User"
mkdir -- "$HOME"
unset REDMINE_API_KEY GITLAB_TOKEN
printf '%s\n' 5 'https://redmine.example.test' 'fixture-redmine-secret' \
    'https://gitlab.example.test' 'fixture-gitlab-secret' 42 '' |
    timeout 10s script -E never -qec 'cat "$installer" | bash' /dev/null >"$root/tty"
grep -q 'Redmine API key' "$root/tty"
grep -q 'GitLab token' "$root/tty"
! grep -q 'fixture-.*-secret' "$root/tty"
grep -q 'fixture-redmine-secret' "$HOME/.local/share/$app/config.local.json"
[[ $(stat -c '%a' "$HOME/.local/share/$app/config.local.json") == 600 ]]

if (($#)); then
    [[ $# == 2 ]] || { printf 'Usage: %s [release-directory release-tag]\n' "$0" >&2; exit 1; }
    export fixture_tag=$2
    cp -- "$1/$package" "$1/SHA256SUMS" "$fixture/"
    export HOME="$root/Packaged Release"
    mkdir -- "$HOME"
    export REDMINE_API_KEY='fixture-redmine-secret' GITLAB_TOKEN='fixture-gitlab-secret'
    run --client manual
    [[ $("$HOME/.local/bin/$app" --version) == "${fixture_tag#v}" ]]
fi
printf 'Linux installer tests passed.\n'
