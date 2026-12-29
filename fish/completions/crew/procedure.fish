function __crew_procedures
    set -l h (crew config CREW_HOME 2>/dev/null); or return
    set -l files $h/procedures/*.md $h/procedures/shared/*.md
    path change-extension '' $files | path basename
end
complete -c crew -n "__crew_command procedure" -a "(__crew_procedures)"
