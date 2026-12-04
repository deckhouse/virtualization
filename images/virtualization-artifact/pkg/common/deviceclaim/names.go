/*
Copyright 2026 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

     http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

// Package deviceclaim names and keeps the resource claims and claim templates through which
// USB and PCI devices reach a virtual machine.
package deviceclaim

import "strings"

const (
	namePrefix         = "d8v-"
	templateNameSuffix = "-template"
)

// ClaimName is the name of the resource claim and of the host device of the device in the virtual machine.
func ClaimName(deviceName string) string {
	return namePrefix + deviceName
}

// TemplateName is the name of the ResourceClaimTemplate the controller keeps for the device.
func TemplateName(deviceName string) string {
	return ClaimName(deviceName) + templateNameSuffix
}

// RequestName is the name of the device request in the template.
// It has no prefix: a new name would change the spec hash of the templates made before the prefix.
func RequestName(deviceName string) string {
	return "req-" + deviceName
}

// LegacyTemplateName is the template name of the releases before the d8v- prefix.
// Virtual machines that started before the update use these templates to migrate.
func LegacyTemplateName(deviceName string) string {
	return deviceName + templateNameSuffix
}

// TemplateNameOfClaim is the name of the template of a device claim, in either naming.
func TemplateNameOfClaim(claimName string) string {
	return claimName + templateNameSuffix
}

// DeviceName returns the device name of a claim or host device name, in either naming.
func DeviceName(claimName string) string {
	return strings.TrimPrefix(claimName, namePrefix)
}

// DeviceNameOfTemplate returns the device name of a template name, in either naming.
func DeviceNameOfTemplate(templateName string) (string, bool) {
	claimName, ok := strings.CutSuffix(templateName, templateNameSuffix)
	if !ok {
		return "", false
	}

	deviceName := DeviceName(claimName)

	return deviceName, deviceName != ""
}
