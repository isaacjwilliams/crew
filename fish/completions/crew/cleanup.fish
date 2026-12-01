complete -c crew -n "__crew_command cleanup" -a "(__crew_tasks)"
complete -c crew -n "__crew_command cleanup" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command cleanup" -l merged -d 'All merged tasks and done spikes with worktrees'
complete -c crew -n "__crew_command cleanup" -l force
