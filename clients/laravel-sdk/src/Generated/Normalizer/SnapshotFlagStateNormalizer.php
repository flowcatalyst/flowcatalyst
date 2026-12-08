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
class SnapshotFlagStateNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\SnapshotFlagState::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\SnapshotFlagState::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\SnapshotFlagState();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('killed', $data) && \is_int($data['killed'])) {
            $data['killed'] = (bool) $data['killed'];
        }
        if (\array_key_exists('clientOverrides', $data) && $data['clientOverrides'] !== null) {
            $values = new \FlowCatalyst\Generated\Runtime\JsonObject();
            foreach ($data['clientOverrides'] as $key => $value) {
                $values[$key] = $this->denormalizer->denormalize($value, \FlowCatalyst\Generated\Model\SnapshotClientOverride::class, 'json', $context);
            }
            $object->setClientOverrides($values);
        }
        elseif (\array_key_exists('clientOverrides', $data) && $data['clientOverrides'] === null) {
            $object->setClientOverrides(null);
        }
        if (\array_key_exists('defaultValue', $data) && $data['defaultValue'] !== null) {
            $object->setDefaultValue($data['defaultValue']);
        }
        elseif (\array_key_exists('defaultValue', $data) && $data['defaultValue'] === null) {
            $object->setDefaultValue(null);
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
        if (\array_key_exists('rules', $data) && $data['rules'] !== null) {
            $values_1 = [];
            foreach ($data['rules'] as $value_1) {
                $values_1[] = $this->denormalizer->denormalize($value_1, \FlowCatalyst\Generated\Model\Rule::class, 'json', $context);
            }
            $object->setRules($values_1);
        }
        elseif (\array_key_exists('rules', $data) && $data['rules'] === null) {
            $object->setRules(null);
        }
        if (\array_key_exists('salt', $data) && $data['salt'] !== null) {
            $object->setSalt($data['salt']);
        }
        elseif (\array_key_exists('salt', $data) && $data['salt'] === null) {
            $object->setSalt(null);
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
        if ($data->isInitialized('clientOverrides') && null !== $data->getClientOverrides()) {
            $values = new \FlowCatalyst\Generated\Runtime\JsonObject();
            foreach ($data->getClientOverrides() as $key => $value) {
                $values[$key] = $value === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($value, 'json', $context));
            }
            $dataArray['clientOverrides'] = $values;
        }
        $dataArray['defaultValue'] = $data->getDefaultValue();
        $dataArray['key'] = $data->getKey();
        $dataArray['killed'] = $data->getKilled();
        if ($data->isInitialized('rules') && null !== $data->getRules()) {
            $values_1 = [];
            foreach ($data->getRules() as $value_1) {
                $values_1[] = $value_1 === null ? null : new \FlowCatalyst\Generated\Runtime\JsonObject($this->normalizer->normalize($value_1, 'json', $context));
            }
            $dataArray['rules'] = $values_1;
        }
        if ($data->isInitialized('salt') && null !== $data->getSalt()) {
            $dataArray['salt'] = $data->getSalt();
        }
        $dataArray['valueType'] = $data->getValueType();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\SnapshotFlagState::class => false];
    }
}