<?php

namespace FlowCatalyst\Generated\Endpoint;

class SetFeatureFlagClientOverride extends \FlowCatalyst\Generated\Runtime\Client\BaseEndpoint implements \FlowCatalyst\Generated\Runtime\Client\Endpoint
{
    protected $appCode;
    protected $key;
    protected $clientId;
    /**
     * @param string $appCode Application code
     * @param string $key Feature flag key
     * @param string $clientId Client ID (clt_...) or client identifier slug
     * @param null|\FlowCatalyst\Generated\Model\SetClientOverrideRequest $requestBody
     * @param array{
     *    "X-On-Behalf-Of"?: string, //Person the calling service account acts for, recorded in audit logs and domain events. Honoured only from service accounts.
     * } $headerParameters
     */
    public function __construct(string $appCode, string $key, string $clientId, ?\FlowCatalyst\Generated\Model\SetClientOverrideRequest $requestBody = null, array $headerParameters = [])
    {
        $this->appCode = $appCode;
        $this->key = $key;
        $this->clientId = $clientId;
        $this->body = $requestBody;
        $this->headerParameters = $headerParameters;
    }
    use \FlowCatalyst\Generated\Runtime\Client\EndpointTrait;
    public function getMethod(): string
    {
        return 'PUT';
    }
    public function getUri(): string
    {
        return str_replace(['{appCode}', '{key}', '{clientId}'], [rawurlencode($this->appCode), rawurlencode($this->key), rawurlencode($this->clientId)], '/api/applications/{appCode}/flags/{key}/clients/{clientId}');
    }
    public function getBody(\Symfony\Component\Serializer\SerializerInterface $serializer, $streamFactory = null): array
    {
        if ($this->body instanceof \FlowCatalyst\Generated\Model\SetClientOverrideRequest) {
            return [['Content-Type' => ['application/json']], \FlowCatalyst\Generated\Runtime\Client\JsonPayload::encode($serializer, $this->body)];
        }
        return [[], null];
    }
    public function getExtraHeaders(): array
    {
        return ['Accept' => ['application/json']];
    }
    protected function getHeadersOptionsResolver(): \Symfony\Component\OptionsResolver\OptionsResolver
    {
        $optionsResolver = parent::getHeadersOptionsResolver();
        $optionsResolver->setDefined(['X-On-Behalf-Of']);
        $optionsResolver->setRequired([]);
        $optionsResolver->setDefaults([]);
        $optionsResolver->addAllowedTypes('X-On-Behalf-Of', ['string']);
        return $optionsResolver;
    }
    /**
     * {@inheritdoc}
     *
     *
     * @return null|\FlowCatalyst\Generated\Model\ClientOverrideResponse|\FlowCatalyst\Generated\Model\ErrorModel
     */
    protected function transformResponseBody(\Psr\Http\Message\ResponseInterface $response, \Symfony\Component\Serializer\SerializerInterface $serializer, ?string $contentType = null)
    {
        $status = $response->getStatusCode();
        $body = (string) $response->getBody();
        if (is_null($contentType) === false && (200 === $status && stripos(strtolower($contentType), 'application/json') !== false)) {
            return $serializer->deserialize($body, 'FlowCatalyst\Generated\Model\ClientOverrideResponse', 'json');
        }
        if (stripos(strtolower($contentType), 'application/json') !== false) {
            return $serializer->deserialize($body, 'FlowCatalyst\Generated\Model\ErrorModel', 'json');
        }
    }
    public function getAuthenticationScopes(): array
    {
        return [];
    }
}