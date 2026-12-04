# Every QEMU/KVM virtual machine in the organization, across every instance with
# the QEMU collector on, in one read instead of one per host.
data "fivenines_organization_qemu_vms" "all" {}

# Which VMs are shut off right now. `vanished = false` drops the tombstones of
# VMs removed from libvirt, which the API lists by default.
data "fivenines_organization_qemu_vms" "shut_off" {
  status   = "shutoff"
  vanished = false
}

output "shut_off_vms" {
  value = [for vm in data.fivenines_organization_qemu_vms.shut_off.organization_qemu_vms : "${vm.host_id}/${vm.vm_name}"]
}

# An empty list only means "no VMs" when something is looking.
output "qemu_collector_coverage" {
  value = "${data.fivenines_organization_qemu_vms.all.collector.enabled_instances} of ${data.fivenines_organization_qemu_vms.all.collector.total_instances} instances"
}
