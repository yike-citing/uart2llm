set(u2_sources "main.c" "link.c" "network.c" "management.c" "telemetry.c" "telemetry_math.c" "cellular_policy.c" "cellular.c" "cellular_ppp.c" "cellular_rndis.c")
set(u2_requires esp_driver_uart esp_driver_usb_serial_jtag esp_driver_tsens esp_wifi esp_netif lwip nvs_flash app_update protocomm esp_timer esp_psram esp_system mbedtls esp_driver_gpio espcoredump spi_flash esp_modem iot_usbh_rndis iot_usbh_cdc iot_eth usb)
idf_component_register(SRCS ${u2_sources}
    INCLUDE_DIRS "."
    REQUIRES ${u2_requires})
