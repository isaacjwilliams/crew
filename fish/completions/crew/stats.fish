complete -c crew -n "__crew_command stats" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command stats" -l all -d 'Every project, not just this one'
complete -c crew -n "__crew_command stats" -l since -x -d 'Tasks merged since this date (YYYY-MM-DD)'
complete -c crew -n "__crew_command stats" -l compare -x -d 'Compare each step before and from this date (YYYY-MM-DD)'
