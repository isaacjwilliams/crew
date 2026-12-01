complete -c crew -n "__crew_command proposals" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command proposals" -l all -d 'Every project, not just this one'
complete -c crew -n "__crew_command proposals" -l any-status -d 'Every status, not just open'
