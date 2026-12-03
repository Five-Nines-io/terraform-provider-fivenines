# Look a service up by name (case-insensitive) instead of hardcoding its UUID
data "fivenines_service" "checkout" {
  name = "Checkout"
}

# Join an instance to it
resource "fivenines_instance" "checkout_web" {
  display_name = "checkout-web-01"
  service_ids  = [data.fivenines_service.checkout.id]
}
