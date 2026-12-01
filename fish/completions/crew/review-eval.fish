complete -c crew -n "__crew_command review-eval" -l project -x -d 'Work on this project' -a "(__crew_projects) all"
complete -c crew -n "__crew_command review-eval" -l task -x -d 'Only the cases from this merged task' -a "(__crew_tasks --status merged)"
complete -c crew -n "__crew_command review-eval" -l limit -x -d 'Run only the first N cases'
complete -c crew -n "__crew_command review-eval" -l rubric -r -F -d 'Review against this rubric instead of the home\'s'
