complete -c crew -n "__crew_subcommand host ''" -a "up down"
complete -c crew -n "__crew_subcommand host up" -l take -d 'Take the crew over from the machine running it'
complete -c crew -n "__crew_subcommand host down" -l force -d 'Hand over even with unpushed work in worktrees'
