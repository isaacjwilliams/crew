complete -c crew -n "__crew_command pause" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command pause" -l all -d 'Every project, not just this one'
complete -c crew -n "__crew_command pause" -l force -d 'Stop its sessions now, without letting them wrap up'
complete -c crew -n "__crew_command pause" -l hook -d 'For a PostToolUse hook: tell a session to wrap up'
