complete -c crew -n "__crew_command new" -l branch -r -d 'Branch name, without BRANCH_PREFIX'
complete -c crew -n "__crew_command new" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command new" -l kind -x -a 'build spike fix refine' -d 'What the task makes'
complete -c crew -n "__crew_command new" -l informs -x -d 'The draft this spike informs' -a "(__crew_tasks --status draft)"
complete -c crew -n "__crew_command new" -l answers -x -d 'The draft\'s item still to learn that this spike answers'
complete -c crew -n "__crew_command new" -l fixes -x -d 'The merged task that introduced the defect this fixes' -a "unknown (__crew_tasks --status merged)"
complete -c crew -n "__crew_command new" -l on -x -d 'Stack on this task\'s unmerged branch' -a "(__crew_tasks)"
complete -c crew -n "__crew_command new" -l goal -x -d 'Make it one of this goal\'s tasks' -a "(__crew_goals)"
