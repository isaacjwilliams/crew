complete -c crew -n "__crew_command decide" -a "(__crew_tasks)"
# crew decide TASK <whose call>: the call is the third word.
complete -c crew -n "__crew_command decide; and test (count (commandline -opc)) -eq 3" -a "user lead worker"
