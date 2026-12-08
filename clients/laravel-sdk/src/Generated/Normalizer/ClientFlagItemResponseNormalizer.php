<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class ClientFlagItemResponseNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\ClientFlagItemResponse::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\ClientFlagItemResponse::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\ClientFlagItemResponse();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('inCode', $data) && \is_int($data['inCode'])) {
            $data['inCode'] = (bool) $data['inCode'];
        }
        if (\array_key_exists('killed', $data) && \is_int($data['killed'])) {
            $data['killed'] = (bool) $data['killed'];
        }
        if (\array_key_exists('allowedValues', $data) && $data['allowedValues'] !== null) {
            $values = [];
            foreach ($data['allowedValues'] as $value) {
                $values[] = $value;
            }
            $object->setAllowedValues($values);
        }
        elseif (\array_key_exists('allowedValues', $data) && $data['allowedValues'] === null) {
            $object->setAllowedValues(null);
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
        }
        if (\array_key_exists('applicationId', $data) && $data['applicationId'] !== null) {
            $object->setApplicationId($data['applicationId']);
        }
        elseif (\array_key_exists('applicationId', $data) && $data['applicationId'] === null) {
            $object->setApplicationId(null);
        }
        if (\array_key_exists('codeDefault', $data) && $data['codeDefault'] !== null) {
            $object->setCodeDefault($data['codeDefault']);
        }
        elseif (\array_key_exists('codeDefault', $data) && $data['codeDefault'] === null) {
            $object->setCodeDefault(null);
        }
        if (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] !== null) {
            $object->setDefaultOverride($data['defaultOverride']);
        }
        elseif (\array_key_exists('defaultOverride', $data) && $data['defaultOverride'] === null) {
            $object->setDefaultOverride(null);
        }
        if (\array_key_exists('description', $data) && $data['description'] !== null) {
            $object->setDescription($data['description']);
        }
        elseif (\array_key_exists('description', $data) && $data['description'] === null) {
            $object->setDescription(null);
        }
        if (\array_key_exists('effectiveReason', $data) && $data['effectiveReason'] !== null) {
            $object->setEffectiveReason($data['effectiveReason']);
        }
        elseif (\array_key_exists('effectiveReason', $data) && $data['effectiveReason'] === null) {
            $object->setEffectiveReason(null);
        }
        if (\array_key_exists('effectiveValue', $data) && $data['effectiveValue'] !== null) {
            $object->setEffectiveValue($data['effectiveValue']);
        }
        elseif (\array_key_exists('effectiveValue', $data) && $data['effectiveValue'] === null) {
            $object->setEffectiveValue(null);
        }
        if (\array_key_exists('governance', $data) && $data['governance'] !== null) {
            $object->setGovernance($data['governance']);
        }
        elseif (\array_key_exists('governance', $data) && $data['governance'] === null) {
            $object->setGovernance(null);
        }
        if (\array_key_exists('inCode', $data) && $data['inCode'] !== null) {
            $object->setInCode($data['inCode']);
        }
        elseif (\array_key_exists('inCode', $data) && $data['inCode'] === null) {
            $object->setInCode(null);
        }
        if (\array_key_exists('key', $data) && $data['key'] !== null) {
            $object->setKey($data['key']);
        }
        elseif (\array_key_exists('key', $data) && $data['key'] === null) {
            $object->setKey(null);
        }
        if (\array_key_exists('killed', $data) && $data['killed'] !== null) {
            $object->setKilled($data['killed']);
        }
        elseif (\array_key_exists('killed', $data) && $data['killed'] === null) {
            $object->setKilled(null);
        }
        if (\array_key_exists('lifecycle', $data) && $data['lifecycle'] !== null) {
            $object->setLifecycle($data['lifecycle']);
        }
        elseif (\array_key_exists('lifecycle', $data) && $data['lifecycle'] === null) {
            $object->setLifecycle(null);
        }
        if (\array_key_exists('override', $data) && $data['override'] !== null) {
            $object->setOverride($this->denormalizer->denormalize($data['override'], \FlowCatalyst\Generated\Model\ClientOverrideResponse::class, 'json', $context));
        }
        elseif (\array_key_exists('override', $data) && $data['override'] === null) {
            $object->setOverride(null);
        }
        if (\array_key_exists('valueType', $data) && $data['valueType'] !== null) {
            $object->setValueType($data['valueType']);
        }
        elseif (\array_key_exists('valueType', $data) && $data['valueType'] === null) {
            $object->setValueType(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        $values = [];
        foreach ($data->getAllowedValues() as $value) {
            $values[] = $value;
        }
        $dataArray['allowedValues'] = $values;
        $dataArray['applicationCode'] = $data->getApplicationCode();
        $dataArray['applicationId'] = $data->getApplicationId();
        $dataArray['codeDefault'] = $data->getCodeDefault();
        $dataArray['defaultOverride'] = $data->getDefaultOverride();
        $dataArray['description'] = $data->getDescription();
        $dataArray['effectiveReason'] = $data->getEffectiveReason();
        $dataArray['effectiveValue'] = $data->getEffectiveValue();
        $dataArray['governance'] = $data->getGovernance();
        $dataArray['inCode'] = $data->getInCode();
        $dataArray['key'] = $data->getKey();
        $dataArray['killed'] = $data->getKilled();
        $dataArray['lifecycle'] = $data->getLifecycle();
        if ($data->isInitialized('override') && null !== $data->getOverride()) {
            $dataArray['override'] = $data->getOverride() === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($data->getOverride(), 'json', $context));
        }
        $dataArray['valueType'] = $data->getValueType();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\ClientFlagItemResponse::class => false];
    }
}