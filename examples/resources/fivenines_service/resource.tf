# A service groups the instances, uptime monitors, tasks and network devices
# behind one business name. Membership is many-to-many: a host can be in
# several services.
resource "fivenines_service" "checkout" {
  name        = "Checkout"
  description = "Cart, payment and receipts"

  # Each list you set replaces that membership; [] empties it.
  uptime_monitor_ids = [fivenines_uptime_monitor.checkout_api.id]
  task_ids           = [fivenines_task.nightly_reconciliation.id]
}

# Membership can also be written from the instance side, but never both for
# one service: here the hosts join through their own service_ids, so the
# service above leaves host_ids unset and just reads them back.
resource "fivenines_instance" "checkout_web" {
  display_name = "checkout-web-01"
  service_ids  = [fivenines_service.checkout.id]
}

# A list you leave unset is not managed: Terraform never sends it, and removing
# a list from the configuration leaves the membership as it is rather than
# emptying it. Set it to [] to empty it.
