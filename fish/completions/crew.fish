# Completions for crew. Each command's are in crew/<command>.fish beside this
# file, and fish offers those files' names as crew's commands. This file holds
# what they share.
complete -c crew -f
# Whether the word after crew is one of the words given, so crew goal new isn't
# taken for crew new. Given '', whether no command is typed yet.
function __crew_command
    set -l words (commandline -opc)
    contains -- "$words[2]" $argv
end
# Whether the command after crew is the first word given, and its subcommand one
# of the others: __crew_subcommand goal new is crew goal new. Given '' as a
# subcommand, whether none is typed yet.
function __crew_subcommand
    set -l words (commandline -opc)
    test "$words[2]" = "$argv[1]"; and contains -- "$words[3]" $argv[2..]
end
# The IDs of the tasks crew list lists, each with its status: crew list's flags
# narrow them.
function __crew_tasks
    crew list $argv 2>/dev/null | string replace -r '^\S+\s+(\S+)\s+(\S+).*' '$1\t$2'
end
# The IDs of the proposals crew proposals lists: its flags narrow them.
function __crew_proposals
    crew proposals $argv 2>/dev/null | string replace -rf '^(\S+).*' '$1'
end
# The open memory suggestions, from crew show, up to the lines typed into the file:
# those of the project --project names, if it's typed.
function __crew_open_suggestions
    # Expanded, so a variable typed after --project gives its value. This comes
    # first, before any local could hide the user's variable of that name.
    # Fish before 4.0 can't expand them, and reads them as typed.
    set -l words (commandline -xpc 2>/dev/null; or commandline -opc)
    set -l project
    if set -l i (contains -i -- --project $words)
        set project --project $words[(math $i + 1)]
    end
    for l in (crew show memory-suggestions $project 2>/dev/null)
        string match -q 'Typed into the file*' -- $l; and return
        string replace -rf '^- \[ \] (\S+) \*\*(.*?)\*\*.*' '$1\t$2' -- $l
    end
end
# The names of the projects registered with crew.
function __crew_projects
    path basename (crew config CREW_HOME 2>/dev/null)/projects/*/ 2>/dev/null
end
# The IDs of every project's goals.
function __crew_goals
    path basename (crew config CREW_HOME 2>/dev/null)/projects/*/goals/*.md 2>/dev/null | path change-extension ''
end
# Offer each command's file name as a command, and load what it completes.
for f in (path dirname (status filename))/crew/*.fish
    complete -c crew -n "__crew_command ''" -a (path basename $f | path change-extension '')
    source $f
end
