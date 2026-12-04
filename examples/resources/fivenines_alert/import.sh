# An alert is imported by its workflow id. Its published version must read as an
# alert (a version's `alert` is not null); a workflow the alert page cannot read
# belongs to fivenines_workflow.
terraform import fivenines_alert.instance_down 1234
