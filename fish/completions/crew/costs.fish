complete -c crew -n "__crew_command costs" -l from -x -d 'First day to count (YYYY-MM-DD)'
complete -c crew -n "__crew_command costs" -l to -x -d 'Last day to count (YYYY-MM-DD)'
complete -c crew -n "__crew_command costs" -l project -x -d 'Only this project' -a "(__crew_projects)"
