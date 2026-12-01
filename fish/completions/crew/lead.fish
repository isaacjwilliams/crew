complete -c crew -n "__crew_command lead" -l hook -d "For a UserPromptSubmit hook: say when the lead's instructions changed"
complete -c crew -n "__crew_command lead" -l project -x -d 'Work on this project (all: every project)' -a "(__crew_projects) all"
