complete -c crew -n "__crew_command status" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command status" -l all -d 'Every project, not just this one'
complete -c crew -n "__crew_command status" -l done -d 'Include merged/done/abandoned'
complete -c crew -n "__crew_command status" -l plain -d 'Print the text, even in a terminal'
