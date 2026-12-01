set -l goal_cmds new start note cap followup done abandon path
complete -c crew -n "__crew_subcommand goal ''" -a "$goal_cmds"
complete -c crew -n "__crew_subcommand goal start note cap followup done abandon path" -a "(__crew_goals)"
complete -c crew -n "__crew_subcommand goal new" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_subcommand goal new" -l max-in-flight -x -d 'How many of its tasks may be in flight at once'
