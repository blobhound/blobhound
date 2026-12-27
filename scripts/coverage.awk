# Go's set profile contains one row per block, weighted by statement count.
function report(name, hit, count, minimum) {
    if (!count) {
        print "Missing coverage for " name
        failed = 1
        return
    }
    line = sprintf("| %s | %d / %d | %.1f%% | %d%% |", name, hit, count, 100*hit/count, minimum)
    print line
    if (summary != "") print line >> summary
    if (100*hit < minimum*count) failed = 1
}
NR > 1 {
    total += $2
    if ($3) covered += $2
    if ($1 ~ /^blobhound\/internal\/vault\//) {
        vault += $2
        if ($3) vaultCovered += $2
    }
}
END {
    summary = ENVIRON["GITHUB_STEP_SUMMARY"]
    header = "| Scope | Statements covered | Coverage | Minimum |\n| --- | ---: | ---: | ---: |"
    print header
    if (summary != "") print header >> summary
    report("CLI and internal packages", covered, total, 90)
    report("Encryption and signatures", vaultCovered, vault, 90)
    exit failed
}
