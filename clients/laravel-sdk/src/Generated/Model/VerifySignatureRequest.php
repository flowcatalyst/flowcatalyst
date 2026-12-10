<?php

namespace FlowCatalyst\Generated\Model;

use FlowCatalyst\Generated\Runtime\AdditionalAndPatternProperties;
use FlowCatalyst\Generated\Runtime\AdditionalPropertiesInterface;
class VerifySignatureRequest implements AdditionalPropertiesInterface
{
    use AdditionalAndPatternProperties;
    /**
     * @var array
     */
    protected $initialized = [];
    public function isInitialized($property): bool
    {
        return array_key_exists($property, $this->initialized);
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @var string|null
     */
    protected $dollarSchema;
    /**
     * Optional filename for manifest entry matching (detached fcsig-v1 or multi-file signed ZIP extraction)
     *
     * @var string|null
     */
    protected $filename;
    /**
     * Base64-encoded payload bytes (or attached signed bundle: signed ZIP, .p7m, or inline PGP message)
     *
     * @var string|null
     */
    protected $payloadBase64;
    /**
     * Base64-encoded detached signature (.fcsig.json, .p7s, or .asc/.sig) when signatureVerification.attached is false
     *
     * @var string|null
     */
    protected $signatureBase64;
    /**
     * A URL to the JSON Schema for this object.
     *
     * @return string|null
     */
    public function getDollarSchema(): ?string
    {
        return $this->dollarSchema;
    }
    /**
     * A URL to the JSON Schema for this object.
     *
     * @param string|null $dollarSchema
     *
     * @return self
     */
    public function setDollarSchema(?string $dollarSchema): self
    {
        $this->initialized['dollarSchema'] = true;
        $this->dollarSchema = $dollarSchema;
        return $this;
    }
    /**
     * Optional filename for manifest entry matching (detached fcsig-v1 or multi-file signed ZIP extraction)
     *
     * @return string|null
     */
    public function getFilename(): ?string
    {
        return $this->filename;
    }
    /**
     * Optional filename for manifest entry matching (detached fcsig-v1 or multi-file signed ZIP extraction)
     *
     * @param string|null $filename
     *
     * @return self
     */
    public function setFilename(?string $filename): self
    {
        $this->initialized['filename'] = true;
        $this->filename = $filename;
        return $this;
    }
    /**
     * Base64-encoded payload bytes (or attached signed bundle: signed ZIP, .p7m, or inline PGP message)
     *
     * @return string|null
     */
    public function getPayloadBase64(): ?string
    {
        return $this->payloadBase64;
    }
    /**
     * Base64-encoded payload bytes (or attached signed bundle: signed ZIP, .p7m, or inline PGP message)
     *
     * @param string|null $payloadBase64
     *
     * @return self
     */
    public function setPayloadBase64(?string $payloadBase64): self
    {
        $this->initialized['payloadBase64'] = true;
        $this->payloadBase64 = $payloadBase64;
        return $this;
    }
    /**
     * Base64-encoded detached signature (.fcsig.json, .p7s, or .asc/.sig) when signatureVerification.attached is false
     *
     * @return string|null
     */
    public function getSignatureBase64(): ?string
    {
        return $this->signatureBase64;
    }
    /**
     * Base64-encoded detached signature (.fcsig.json, .p7s, or .asc/.sig) when signatureVerification.attached is false
     *
     * @param string|null $signatureBase64
     *
     * @return self
     */
    public function setSignatureBase64(?string $signatureBase64): self
    {
        $this->initialized['signatureBase64'] = true;
        $this->signatureBase64 = $signatureBase64;
        return $this;
    }
    public function definedProperties(): array
    {
        return ['dollarSchema' => ['$schema', 'getDollarSchema', 'setDollarSchema'], 'filename' => ['filename', 'getFilename', 'setFilename'], 'payloadBase64' => ['payloadBase64', 'getPayloadBase64', 'setPayloadBase64'], 'signatureBase64' => ['signatureBase64', 'getSignatureBase64', 'setSignatureBase64']];
    }
}