package main

func PayHandler() {
	PayOrder()
}

func PayOrder() {
	UpdateOrder()
}

func UpdateOrder() {
	validateOrder()
	orderUpdate()
}

func validateOrder() {}
