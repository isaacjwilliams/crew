complete -c crew -n "__crew_command propose" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command propose" -l why -r -d 'The idea, and why it is worth keeping'
complete -c crew -n "__crew_command propose" -l revisit-when -r -d 'What would make it worth acting on'
complete -c crew -n "__crew_command propose" -l source -x -a 'lead user gardener misses worker:' -d 'Who wrote it'
