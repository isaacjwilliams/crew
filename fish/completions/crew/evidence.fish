complete -c crew -n "__crew_command evidence" -a "(__crew_tasks)"
complete -c crew -n "__crew_command evidence" -F
complete -c crew -n "__crew_command evidence" -l push -d 'Send the evidence repo the commits it lacks'
complete -c crew -n "__crew_command evidence; and __fish_contains_opt push" -l project -x -d 'Work on this project' -a "(__crew_projects)"
