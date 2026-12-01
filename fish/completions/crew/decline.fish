complete -c crew -n "__crew_command decline" -a "(__crew_open_suggestions)"
complete -c crew -n "__crew_command decline" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command decline" -l why -r -d 'Why the user turned it down'
