complete -c crew -n "__crew_command record-evidence" -a "(__crew_tasks)"
complete -c crew -n "__crew_command record-evidence" -l on -x -d 'The commit the check ran on'
complete -c crew -n "__crew_command record-evidence" -l ran -x -d 'What ran and what it showed'
complete -c crew -n "__crew_command record-evidence" -l not-run -x -d 'Why it couldn\'t run, and what to try'
