# Compare rendered zone definitions with nginx -T. The optional host check
# excludes only the TLS placeholder whose complete contents were verified.
function conflict(message) {
    print message > "/dev/stderr"
    exit 1
}
function matches_host(name,    suffix, prefix) {
    name = tolower(name)
    sub(/\.$/, "", name)
    if (name == host || name == "." host) return 1
    sub(/^\*\./, ".", name)
    if (substr(name, 1, 1) == ".") {
        suffix = substr(host, length(host) - length(name) + 1)
        return length(host) > length(name) && suffix == name
    }
    if (substr(name, length(name)-1) == ".*") {
        prefix = substr(name, 1, length(name)-1)
        return index(host, prefix) == 1
    }
    return 0
}
function token(value,    name) {
    if (value == "") return
    if (directive == "") {
        directive = value
        return
    }
    if (candidate && directive ~ /^limit_(req|conn)_zone$/ && value ~ /^zone=[^:]+:/) {
        split(value, parts, /[=:]/)
        zones[parts[2]] = 1
    }
    if (candidate || skip) return
    if (host != "" && directive == "server_name" && matches_host(value))
        conflict("Nginx name already in use: " host)
    if (value ~ /^(zone=|keys_zone=|shared:)/) {
        split(value, parts, /[=:]/)
        if (parts[2] in zones) conflict("Nginx shared zone already in use: " parts[2])
    }
    if (directive == "zone" && value in zones)
        conflict("Nginx upstream zone already in use: " value)
}
FNR == 1 {
    candidate = (NR == 1)
    skip = 0
    directive = word = quote = ""
}
/^# configuration file / && quote == "" {
    skip = (placeholder != "" && $0 == "# configuration file " placeholder ":")
    directive = word = ""
    next
}
{
    # Directives can span lines or share a line. Quoted values may contain
    # delimiters, and a commented example is not an active directive.
    line = $0 " "
    for (i = 1; i <= length(line); i++) {
        c = substr(line, i, 1)
        if (c == "\\") { word = word substr(line, ++i, 1); continue }
        if (quote != "") {
            if (c == quote) quote = ""
            else word = word c
        } else if (c == "\"" || c == "\047") quote = c
        else if (c == "#" && word == "") break
        else if (c ~ /[[:space:];{}]/) {
            token(word)
            word = ""
            if (c ~ /[;{}]/) directive = ""
        } else word = word c
    }
}
