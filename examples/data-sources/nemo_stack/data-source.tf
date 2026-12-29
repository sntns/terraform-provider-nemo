# A stack that another configuration installs, with its records in the same bucket.
data "nemo_stack" "shop" {
  name    = "shop"
  records = "s3://shop-deployments/records?region=eu-west-1"
}

output "api_version" {
  value = data.nemo_stack.shop.installations["api"].version
}

output "database_url" {
  value     = data.nemo_stack.shop.outputs["database"]["url"]
  sensitive = true
}
