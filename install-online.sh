#!/usr/bin/env bash
set -euo pipefail
umask 077

app=redmine-gitlab-mcp
repository=https://github.com/aNNiPAk/redmine-gitlab-mcp
archive_name=$app-linux-amd64.tar.gz

fail() { printf 'Installation failed: %s\n' "$*" >&2; exit 1; }

json_quote() {
    local LC_ALL=C value=$1 quoted='"' char code escape i
    for ((i=0; i<${#value}; i++)); do
        char=${value:i:1}
        case "$char" in
            '"'|'\') quoted+='\'; quoted+=$char ;;
            *)
                printf -v code '%d' "'$char"
                if ((code < 32)); then
                    printf -v escape '\\u%04x' "$code"
                    quoted+=$escape
                else
                    quoted+=$char
                fi
                ;;
        esac
    done
    printf '%s"' "$quoted"
}

ask() {
    local target=$1 prompt=$2
    printf '%s: ' "$prompt" >&3
    if [[ ${3:-} == secret ]]; then
        IFS= read -rs "$target" <&3 || fail 'Input ended before setup was complete.'
        printf '\n' >&3
    else
        IFS= read -r "$target" <&3 || fail 'Input ended before setup was complete.'
    fi
}

configure() {
    local dest=$1 redmine_url gitlab_url project redmine_key='' gitlab_token='' alias_name alias_project aliases=''
    local -A seen_aliases=()
    if ((non_interactive)); then
        redmine_url=${REDMINE_URL:-}
        gitlab_url=${GITLAB_URL:-}
        project=${GITLAB_PROJECT:-}
        [[ -n ${REDMINE_API_KEY:-} && -n ${GITLAB_TOKEN:-} ]] ||
            fail 'Set REDMINE_API_KEY and GITLAB_TOKEN in the environment for initial non-interactive setup.'
    else
        ask redmine_url 'Redmine URL'
        if [[ -z ${REDMINE_API_KEY:-} ]]; then ask redmine_key 'Redmine API key' secret; fi
        ask gitlab_url 'GitLab URL'
        if [[ -z ${GITLAB_TOKEN:-} ]]; then ask gitlab_token 'GitLab token' secret; fi
        ask project 'Default GitLab project ID or full namespace/path'
        [[ -n ${REDMINE_API_KEY:-$redmine_key} && -n ${GITLAB_TOKEN:-$gitlab_token} ]] || fail 'Both API credentials are required.'
        while true; do
            ask alias_name 'Project alias (blank to finish)'
            [[ -n $alias_name ]] || break
            [[ $alias_name =~ ^[a-zA-Z0-9][a-zA-Z0-9_.-]*$ ]] || fail 'Invalid project alias.'
            [[ ! ${seen_aliases[${alias_name,,}]+exists} ]] || fail 'Duplicate project alias.'
            seen_aliases[${alias_name,,}]=1
            ask alias_project 'Project ID or full namespace/path'
            [[ -n $alias_project ]] || fail 'An alias requires a project.'
            aliases+=${aliases:+,}$(json_quote "$alias_name"):$(json_quote "$alias_project")
        done
    fi
    [[ $redmine_url == http://?* || $redmine_url == https://?* ]] || fail 'Provide an HTTP(S) Redmine URL.'
    [[ $gitlab_url == http://?* || $gitlab_url == https://?* ]] || fail 'Provide an HTTP(S) GitLab URL.'
    [[ -n $project ]] || fail 'A default GitLab project is required.'
    {
        printf '{\n  "redmineUrl": %s,\n  "gitlabUrl": %s,\n  "gitlabProject": %s' \
            "$(json_quote "$redmine_url")" "$(json_quote "$gitlab_url")" "$(json_quote "$project")"
        if [[ -n $redmine_key ]]; then printf ',\n  "redmineApiKey": %s' "$(json_quote "$redmine_key")"; fi
        if [[ -n $gitlab_token ]]; then printf ',\n  "gitlabToken": %s' "$(json_quote "$gitlab_token")"; fi
        if [[ -n $aliases ]]; then printf ',\n  "gitlabProjects": {%s}' "$aliases"; fi
        printf '\n}\n'
    } >"$dest"
}

# Locate and replace only the requested JSON member. The parser validates the
# entire file first so comments, trailing commas, and ambiguous keys fall back
# to manual setup. Other values and their formatting are copied verbatim.
edit_client_json() {
    local source=$1 path=$2 entry=$3
    MCP_JSON_PATH=$path MCP_JSON_ENTRY=$entry LC_ALL=C awk -f /dev/fd/3 "$source" 3<<'AWK'
        function skip() {
            while (p <= length(src) && substr(src,p,1) ~ /[ \t\r\n]/) p++
        }
        function string_token(    begin,c,hex,value) {
            begin=p++
            while (p <= length(src)) {
                c=substr(src,p++,1)
                if (c=="\"") return substr(src,begin,p-begin)
                if (c ~ /[[:cntrl:]]/) exit 2
                if (c=="\\") {
                    c=substr(src,p++,1)
                    if (c=="u") {
                        hex=substr(src,p,4)
                        if (length(hex)!=4 || hex ~ /[^0-9a-fA-F]/) exit 2
                        p+=4
                    } else if (index("\"\\/bfnrt",c)==0 || c=="") exit 2
                }
            }
            exit 2
        }
        function key_name(token,    value,i,c,h,j) {
            # Managed keys are ASCII, including when written as JSON escapes.
            for (i=2; i<length(token); i++) {
                c=substr(token,i,1)
                if (c=="\\") {
                    c=substr(token,++i,1)
                    if (c=="u") {
                        h=0
                        for (j=1;j<=4;j++) h=h*16+index("0123456789abcdef",tolower(substr(token,i+j,1)))-1
                        if (h<32 || h>126) return ""
                        c=sprintf("%c",h)
                        i+=4
                    } else if (c!="\"" && c!="\\" && c!="/") return ""
                }
                value=value c
            }
            return value
        }
        function value(level, depth,    c,key,child,begin,count,tail) {
            if (depth>64) exit 2
            skip()
            begin=p
            c=substr(src,p,1)
            if (level>=0) {
                if (start[level]) exit 2
                start[level]=p
                type[level]=c
            }
            if (c=="{" || c=="[") {
                p++
                skip()
                tail=(c=="{" ? "}" : "]")
                if (substr(src,p,1)!=tail) {
                    while (1) {
                        child=-1
                        if (c=="{") {
                            if (substr(src,p,1)!="\"") exit 2
                            key=string_token()
                            if (level>=0 && level<levels && key_name(key)==target[level+1]) child=level+1
                            skip()
                            if (substr(src,p++,1)!=":") exit 2
                        }
                        value(child,depth+1)
                        count++
                        skip()
                        if (substr(src,p,1)==tail) break
                        if (substr(src,p++,1)!=",") exit 2
                        skip()
                    }
                }
                if (level>=0) members[level]=count
                p++
            } else if (c=="\"") {
                string_token()
            } else if (match(substr(src,p), /^(true|false|null|-?(0|[1-9][0-9]*)(\.[0-9]+)?([eE][+-]?[0-9]+)?)/)) {
                p+=RLENGTH
            } else exit 2
            if (level>=0) finish[level]=p
        }
        { src=src $0 "\n" }
        END {
            p=1
            levels=split(ENVIRON["MCP_JSON_PATH"],target,"/")
            entry=ENVIRON["MCP_JSON_ENTRY"]
            value(0,0)
            skip()
            if (p<=length(src) || type[0]!="{") exit 2
            if (start[levels]) {
                printf "%s%s%s",substr(src,1,start[levels]-1),entry,substr(src,finish[levels])
                exit 0
            }
            for (level=1; level<=levels && start[level]; level++)
                if (type[level]!="{") exit 2
            for (i=levels;i>level;i--) entry="{\"" target[i] "\":" entry "}"
            insertion=finish[level-1]-1
            printf "%s%s\"%s\":%s%s",substr(src,1,insertion-1),(members[level-1] ? "," : ""),target[level],entry,substr(src,insertion)
        }
AWK
}

main() {
    client=''
    opencode_version=''
    non_interactive=0
    while (($#)); do
        case "$1" in
            --client) (($# >= 2)) || fail 'Missing client.'; client=$2; shift ;;
            --opencode-version) (($# >= 2)) || fail 'Missing OpenCode version.'; opencode_version=$2; shift ;;
            --non-interactive) non_interactive=1 ;;
            --help)
                printf 'Usage: bash install-online.sh [--non-interactive --client copilot|opencode|pi|zed|manual] [--opencode-version 1|2]\n'
                exit 0 ;;
            *) fail 'Unknown installer option.' ;;
        esac
        shift
    done

    for utility in uname curl tar sha256sum awk mktemp mkdir chmod cp mv rm rmdir ln readlink cmp wc; do
        command -v "$utility" >/dev/null || fail "Required command unavailable: $utility"
    done
    [[ $(uname -s) == Linux && $(uname -m) == x86_64 ]] || fail 'This bootstrap requires Linux x86_64.'
    [[ ${HOME:-} == /* ]] || fail 'HOME must be an absolute path.'
    if ((!non_interactive)); then
        if ! { exec 3<>/dev/tty; } 2>/dev/null; then
            fail 'No terminal available. Use --non-interactive --client manual with a configuration or environment variables.'
        fi
        if [[ -z $client ]]; then
            printf '1. Copilot Global (separate from .vscode/mcp.json)\n2. OpenCode\n3. Pi\n4. Zed\n5. Manual\n' >&3
            ask choice 'MCP client [1–5]'
            case "$choice" in
                1) client=copilot ;; 2) client=opencode ;; 3) client=pi ;; 4) client=zed ;; 5) client=manual ;;
                *) fail 'Choose a number from 1 to 5.' ;;
            esac
        fi
    fi
    case "$client" in copilot|opencode|pi|zed|manual) ;; *) fail 'Select a client with --client.' ;; esac
    if [[ $client == opencode ]]; then
        if [[ -z $opencode_version ]] && ((!non_interactive)); then ask opencode_version 'OpenCode major version (1 or 2)'; fi
        [[ $opencode_version == 1 || $opencode_version == 2 ]] || fail 'OpenCode requires --opencode-version 1 or 2.'
    fi

    data_dir=${XDG_DATA_HOME:-"$HOME/.local/share"}
    config_home=${XDG_CONFIG_HOME:-"$HOME/.config"}
    bin_dir=$HOME/.local/bin
    install_dir=$data_dir/$app
    launcher=$bin_dir/$app
    binary=$install_dir/$app
    config=$install_dir/config.local.json
    lock=$data_dir/.$app.lock
    [[ $data_dir == /* && $config_home == /* ]] || fail 'XDG directories must be absolute paths.'
    mkdir -p -- "$data_dir" "$bin_dir"
    mkdir -- "$lock" 2>/dev/null || fail 'Another installation is active or an interrupted installation left a lock.'
    work=''
    client_temp=''
    old_moved=0
    new_installed=0
    link_created=0
    complete=0

    cleanup() {
        local status=$? keep_work=0
        trap - EXIT INT TERM
        if ((!complete)); then
            if ((link_created)); then rm -f -- "$launcher" || status=1; fi
            if ((new_installed)); then
                mv -T -- "$install_dir" "$work/rejected" || { status=1; keep_work=1; }
            fi
            if ((old_moved && !keep_work)); then
                mv -T -- "$work/previous" "$install_dir" || { status=1; keep_work=1; }
            fi
        fi
        if [[ -n $client_temp ]]; then rm -f -- "$client_temp" || status=1; fi
        if [[ -n $work ]]; then
            if ((keep_work)); then
                printf 'Rollback could not finish. Previous files are retained in %s\n' "$work" >&2
            else
                rm -rf -- "$work" || status=1
            fi
        fi
        rmdir -- "$lock" || status=1
        exit "$status"
    }
    trap cleanup EXIT
    trap 'exit 130' INT
    trap 'exit 143' TERM
    work=$(mktemp -d -- "$data_dir/.$app.XXXXXXXX")
    stage=$work/stage
    mkdir -- "$stage"
    if [[ -L $install_dir || ( -e $install_dir && ! -d $install_dir ) ]]; then fail 'Unsafe installation directory.'; fi
    if [[ -e $launcher || -L $launcher ]]; then
        [[ -L $launcher && $(readlink -- "$launcher") == "$binary" ]] || fail 'The launcher path is already used by another file.'
    fi
    if [[ -d $install_dir ]]; then
        for file in "$binary" "$config" "$install_dir/README.md"; do
            if [[ -L $file || ( -e $file && ! -f $file ) ]]; then fail 'Unsafe file in existing installation.'; fi
        done
        cp -a -- "$install_dir/." "$stage/"
        chmod 700 -- "$stage"
    fi

    https_curl() {
    curl -q --fail --silent --show-error --proto '=https' --proto-redir '=https' \
            --connect-timeout 15 --max-time 180 "$@"
    }

    release_headers=$(https_curl --output /dev/null --dump-header - "$repository/releases/latest") ||
        fail 'Could not resolve the latest GitHub release.'
    release_page=$(LC_ALL=C awk '
        tolower($0) ~ /^location:[ \t]*/ {
            sub(/^[^:]*:[ \t]*/, ""); sub(/\r$/, "")
            found++; location=$0
        }
        END { if (found != 1) exit 1; print location }
    ' <<<"$release_headers") || fail 'GitHub did not return a unique release redirect.'
    tag=${release_page#"$repository/releases/tag/"}
    [[ $release_page == "$repository/releases/tag/$tag" && $tag =~ ^v[0-9]+\.[0-9]+\.[0-9]+([.-][A-Za-z0-9.-]+)?$ ]] ||
        fail 'GitHub did not resolve latest to a supported release tag.'
    release_url=$repository/releases/download/$tag
    printf 'Downloading release %s…\n' "$tag"
    https_curl --location --output "$work/$archive_name" "$release_url/$archive_name"
    https_curl --location --output "$work/SHA256SUMS" "$release_url/SHA256SUMS"
    expected=$(LC_ALL=C awk -v file="$archive_name" '
        $2 == file || $2 == "*" file {
            found++
            if (NF != 2 || length($1) != 64 || $1 ~ /[^0-9a-fA-F]/) invalid=1
            hash = tolower($1)
        }
        END { if (invalid || found != 1) exit 1; print hash }
    ' "$work/SHA256SUMS") || fail 'SHA256SUMS must contain exactly one checksum for the Linux archive.'
    actual=$(sha256sum <"$work/$archive_name")
    [[ ${actual%% *} == "$expected" ]] || fail 'Release archive checksum does not match SHA256SUMS.'

    LC_ALL=C tar --quoting-style=escape -tzf "$work/$archive_name" >"$work/members" ||
        fail 'Could not list archive members.'
    LC_ALL=C awk -v app="$app" '
        $0 == app { binaries++ ; next }
        $0 == "README.md" { readmes++ ; next }
        { unsafe=1 }
        END { if (unsafe || binaries != 1 || readmes != 1) exit 1 }
    ' "$work/members" || fail 'Archive must contain only the executable and README.md, one of each.'
    LC_ALL=C tar --quoting-style=escape -tvzf "$work/$archive_name" >"$work/types" ||
        fail 'Could not inspect archive metadata.'
    LC_ALL=C awk 'substr($0,1,1) != "-" { unsafe=1 } END { if (unsafe || NR != 2) exit 1 }' "$work/types" ||
        fail 'Archive contains a non-regular file.'
    # Stream named regular members to controlled destinations instead of letting
    # tar create paths or apply ownership, permissions and link metadata.
    rm -f -- "$stage/$app" "$stage/README.md"
    tar -xOzf "$work/$archive_name" -- "$app" >"$stage/$app"
    tar -xOzf "$work/$archive_name" -- README.md >"$stage/README.md"
    chmod 700 -- "$stage/$app"
    version=$("$stage/$app" --version 2>/dev/null) || fail 'The downloaded executable did not start.'
    [[ v$version == "$tag" ]] || fail 'The executable version does not match the release tag.'
    if [[ ! -f $stage/config.local.json ]]; then configure "$stage/config.local.json"; fi
    chmod 600 -- "$stage/config.local.json"

    # Client setup is staged before the install is replaced. Its final rename
    # is the last operation in the transaction.
    client_path=''
    case "$client" in
        copilot) client_path=${COPILOT_HOME:-"$HOME/.copilot"}/mcp-config.json; client_key=mcpServers ;;
        pi) client_path=${PI_CODING_AGENT_DIR:-"$HOME/.pi/agent"}/mcp.json; client_key=mcpServers ;;
        zed) client_path=$config_home/zed/settings.json; client_key=context_servers ;;
        opencode)
            client_path=$config_home/opencode/opencode.json
            client_key=mcp
            [[ $opencode_version != 2 ]] || client_key=mcp/servers
            if [[ -e ${client_path}c || -L ${client_path}c ]]; then
                printf 'OpenCode JSONC detected. Use the manual registration shown below to preserve it.\n' >&2
                client_path=''
            fi
            ;;
    esac
    if [[ -n $client_path ]]; then
        [[ $client_path == /* ]] || fail 'Client configuration must have an absolute path.'
        if [[ -L $client_path || ( -e $client_path && ! -f $client_path ) ]]; then
            printf 'Client configuration is a link or special file. Register the server manually.\n' >&2
            client_path=''
        else
            mkdir -p -- "${client_path%/*}"
            client_temp=$(mktemp -- "${client_path%/*}/.$app.XXXXXXXX")
            printf '{}\n' >"$work/empty.json"
            source=$work/empty.json
            if [[ -e $client_path ]]; then source=$client_path; fi
            command_json=$(json_quote "$binary")
            entry="{\"command\":$command_json,\"args\":[]}"
            if [[ $client == opencode ]]; then entry="{\"type\":\"local\",\"command\":[$command_json]}"; fi
            if [[ $(wc -c <"$source") -gt 1048576 ]] ||
                ! edit_client_json "$source" "$client_key/$app" "$entry" >"$client_temp"; then
                printf 'Client configuration is large, ambiguous, or contains unsupported JSON. Register the server manually.\n' >&2
                rm -f -- "$client_temp"
                client_temp=''
                client_path=''
            fi
        fi
    fi

    if [[ -d $install_dir ]]; then
        mv -T -- "$install_dir" "$work/previous"
        old_moved=1
    fi
    mv -T -- "$stage" "$install_dir"
    new_installed=1
    if [[ ! -L $launcher ]]; then
        ln -s -- "$binary" "$launcher"
        link_created=1
    fi
    if [[ -n $client_temp ]]; then
        mv -T -- "$client_temp" "$client_path"
        client_temp=''
    fi
    complete=1

    printf 'Installed: %s\nLauncher: %s\nServer configuration: %s\n' "$binary" "$launcher" "$config"
    if [[ -n $client_path ]]; then
        printf 'Client configuration: %s\n' "$client_path"
    else
        printf 'Register this stdio command in your MCP client: %s\n' "$binary"
    fi
    case ":$PATH:" in *":$bin_dir:"*) ;; *) printf 'For terminal use, add %s to PATH in your shell configuration.\n' "$bin_dir" ;; esac
    printf 'Restart the selected client. Use "%s" --doctor to check API connectivity.\n' "$binary"
}

# Parse the installer body before making changes when fed by curl | bash.
main "$@"
