# The stacks whose records are in this bucket.
list "nemo_stack" "all" {
  provider         = nemo
  include_resource = true

  config {
    records = "s3://shop-deployments/records?region=eu-west-1"
  }
}
