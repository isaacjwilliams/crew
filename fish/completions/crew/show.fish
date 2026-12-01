# This completes crew path too, which takes what crew show takes.
set -l show_types task proposal goal memory memory-suggestions file
# Whether it's crew show or crew path, with one of the type words given typed
# after it: '' for none yet.
function __crew_showing
    set -l words (commandline -opc)
    contains -- "$words[2]" show path; and contains -- "$words[3]" $argv
end
# The names of the free-form files crew show file finds.
function __crew_free_files
    set -l h (crew config CREW_HOME 2>/dev/null); or return
    set -l files $h/reports/* $h/logs/* $h/news/*.log $h/projects/*/review-eval/*
    path filter -f $files | path basename
end
complete -c crew -n "__crew_showing ''" -a "$show_types"
complete -c crew -n "__crew_showing '' task" -a "(__crew_tasks)"
complete -c crew -n "__crew_showing proposal" -a "(__crew_proposals --any-status)"
complete -c crew -n "__crew_showing goal" -a "(__crew_goals)"
complete -c crew -n "__crew_showing file" -a "(__crew_free_files)"
complete -c crew -n "__crew_showing memory memory-suggestions file" -l project -x -d 'Of this project' -a "(__crew_projects)"
